package config

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/RainYuGG/schema-comparison/internal/model"
)

type compiledRule struct {
	re       *regexp.Regexp
	template string
}

// Matcher resolves actual Oracle schema/grantee names to logical names and evaluates ignore rules.
type Matcher struct {
	schemaRules  []compiledRule
	granteeRules []compiledRule
	ignoreRules  []IgnoreRule
}

// NewMatcher compiles regex schema/grantee rules and validates glob ignore rules.
func NewMatcher(rules []SchemaRule, granteeRules []SchemaRule, ignoreRules []IgnoreRule) (*Matcher, error) {
	sr, err := compileSchemaRules("schema_rules", rules)
	if err != nil {
		return nil, err
	}
	gr, err := compileSchemaRules("grantee_rules", granteeRules)
	if err != nil {
		return nil, err
	}
	for i, ir := range ignoreRules {
		glob := ir.NameGlob
		if glob == "" {
			return nil, fmt.Errorf("ignore_rules[%d].name_glob is required", i)
		}
		if _, err := path.Match(glob, "TEST"); err != nil {
			return nil, fmt.Errorf("ignore_rules[%d].name_glob %q invalid: %w", i, glob, err)
		}
	}
	return &Matcher{
		schemaRules:  sr,
		granteeRules: gr,
		ignoreRules:  append([]IgnoreRule(nil), ignoreRules...),
	}, nil
}

func compileSchemaRules(field string, rules []SchemaRule) ([]compiledRule, error) {
	out := make([]compiledRule, 0, len(rules))
	for i, r := range rules {
		if strings.TrimSpace(r.Pattern) == "" {
			return nil, fmt.Errorf("%s[%d].pattern is required", field, i)
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			return nil, fmt.Errorf("%s[%d].pattern %q invalid: %w", field, i, r.Pattern, err)
		}
		out = append(out, compiledRule{re: re, template: r.LogicalOwner})
	}
	return out, nil
}

func applyRules(name string, rules []compiledRule) (string, bool) {
	for _, r := range rules {
		loc := r.re.FindStringSubmatchIndex(name)
		if loc != nil {
			expanded := string(r.re.ExpandString(nil, r.template, name, loc))
			return strings.ToUpper(strings.TrimSpace(expanded)), true
		}
	}
	return "", false
}

// ResolveOwners maps actual Oracle owners present on a DB to logical owner names.
// Precedence:
//  1. If dbCfg.Owners is non-empty, only users in that allowlist are considered.
//  2. Per-DB dbCfg.OwnerMap overrides take precedence over global SchemaRules.
//  3. Global SchemaRules match any remaining existingUsers.
func (m *Matcher) ResolveOwners(dbCfg DBConfig, existingUsers []string) map[string]string {
	existingSet := make(map[string]struct{}, len(existingUsers))
	for _, u := range existingUsers {
		existingSet[strings.ToUpper(strings.TrimSpace(u))] = struct{}{}
	}

	explicitFilter := make(map[string]struct{}, len(dbCfg.Owners))
	for _, o := range dbCfg.Owners {
		explicitFilter[strings.ToUpper(strings.TrimSpace(o))] = struct{}{}
	}

	upperOverrides := make(map[string]string, len(dbCfg.OwnerMap))
	for k, v := range dbCfg.OwnerMap {
		upperOverrides[strings.ToUpper(strings.TrimSpace(k))] = strings.ToUpper(strings.TrimSpace(v))
	}

	result := make(map[string]string)

	// Candidate list: either explicit dbCfg.Owners (intersected with existingUsers if provided)
	// or all existingUsers.
	candidates := make([]string, 0, len(existingUsers))
	if len(explicitFilter) > 0 {
		for u := range explicitFilter {
			if len(existingSet) == 0 {
				candidates = append(candidates, u)
			} else if _, ok := existingSet[u]; ok {
				candidates = append(candidates, u)
			}
		}
	} else {
		for u := range existingSet {
			candidates = append(candidates, u)
		}
	}

	for _, actual := range candidates {
		if logical, ok := upperOverrides[actual]; ok {
			result[actual] = logical
			continue
		}
		if logical, matched := applyRules(actual, m.schemaRules); matched {
			result[actual] = logical
			continue
		}
		if len(explicitFilter) > 0 {
			// Explicitly requested owner without a rename rule maps to itself.
			result[actual] = actual
		}
	}
	return result
}

// ResolveGrantee normalizes a privilege grantee using the DB's ownerMap first, then GranteeRules.
func (m *Matcher) ResolveGrantee(grantee string, ownerMap map[string]string) string {
	upper := strings.ToUpper(strings.TrimSpace(grantee))
	if logical, ok := ownerMap[upper]; ok {
		return logical
	}
	if logical, matched := applyRules(upper, m.granteeRules); matched {
		return logical
	}
	return upper
}

// IsIgnored returns true if key matches any configured IgnoreRule.
func (m *Matcher) IsIgnored(key model.ObjectKey) bool {
	for _, rule := range m.ignoreRules {
		if rule.ObjectType != "" && rule.ObjectType != "*" && !strings.EqualFold(rule.ObjectType, string(key.Type)) {
			continue
		}
		if rule.LogicalOwner != "" && rule.LogicalOwner != "*" && !strings.EqualFold(rule.LogicalOwner, key.LogicalOwner) {
			continue
		}
		matched, err := path.Match(strings.ToUpper(rule.NameGlob), strings.ToUpper(key.Name))
		if err == nil && matched {
			return true
		}
	}
	return false
}
