package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Table identifies the parent for suppressing cascading differences.
// Name and Qualifier are separate to avoid concatenating quoted identifiers.
type Key struct {
	Owner, Table, Kind, Name, Qualifier string
	Generated                           bool
}
type Attributes map[string]string
type Object struct {
	Key
	Attrs Attributes
}

func NodeID(k Key) string {
	body, _ := json.Marshal(k)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:16])
}

func Ancestors(k Key) []Key {
	if k.Kind == "OWNER" {
		return nil
	}
	path := []Key{{Owner: k.Owner, Kind: "OWNER", Name: k.Owner}}
	if k.Kind == "TABLE" {
		return path
	}
	if k.Table != "" {
		path = append(path, Key{Owner: k.Owner, Table: k.Table, Kind: "TABLE", Name: k.Table})
	}
	if k.Kind != "CATEGORY" {
		path = append(path, Key{Owner: k.Owner, Table: k.Table, Kind: "CATEGORY", Name: k.Kind})
	}
	return path
}

type Stats struct {
	Total     int `json:"total"`
	Changed   int `json:"changed"`
	Missing   int `json:"missing"`
	Different int `json:"different"`
}

func (s *Stats) Record(missing, different bool, delta int) {
	s.Total += delta
	if missing || different {
		s.Changed += delta
	}
	if missing {
		s.Missing += delta
	}
	if different {
		s.Different += delta
	}
}
