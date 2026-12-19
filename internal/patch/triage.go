package patch

import (
	"github.com/RainYuGG/schema-comparison/internal/model"
)

// Severity classifies operational urgency for remediation triage.
type Severity string

const (
	SevP0 Severity = "P0" // Functional / data integrity risk: missing table/column, column type/nullability, PK/UK/FK, disabled trigger
	SevP1 Severity = "P1" // Performance / partition risk: missing/mismatched index or partition
	SevP2 Severity = "P2" // Access / code drift: synonyms, privileges, views, PL/SQL, trigger code
	SevP3 Severity = "P3" // Cleanup / low risk: EXTRA stray objects/items, sequence cache, minor table attrs
)

// SeverityRank returns sort order (P0=0 .. P3=3).
func SeverityRank(s Severity) int {
	switch s {
	case SevP0:
		return 0
	case SevP1:
		return 1
	case SevP2:
		return 2
	default:
		return 3
	}
}

// ClassifySeverity assigns P0..P3 to a discrepancy based on object type, detail kind, and action.
func ClassifySeverity(objType model.ObjectType, detailKind string, action model.DiffAction, status model.DiffStatus) Severity {
	if status == model.StatusExtra || action == model.ActionExtra {
		return SevP3
	}
	switch objType {
	case model.ObjTable:
		switch detailKind {
		case "COLUMN", "CONSTRAINT", "OBJECT":
			return SevP0
		case "PARTITION_POLICY":
			return SevP1
		default:
			return SevP3
		}
	case model.ObjTablePartition, model.ObjIndex:
		return SevP1
	case model.ObjTrigger:
		if detailKind == "TRIGGER_ATTR" && action == model.ActionMismatch {
			return SevP2
		}
		if detailKind == "OBJECT" && action == model.ActionMissing {
			return SevP0
		}
		return SevP2
	case model.ObjSynonym, model.ObjTabPriv, model.ObjView, model.ObjPLSQL:
		return SevP2
	case model.ObjSequence:
		if action == model.ActionMissing {
			return SevP0
		}
		return SevP3
	default:
		return SevP2
	}
}

// ClassifyDetailRow assigns P0..P3 to a DiffDetailRow (elevating disabled triggers to P0).
func ClassifyDetailRow(d model.DiffDetailRow, objStatus model.DiffStatus) Severity {
	if d.Key.Type == model.ObjTrigger && d.DetailKind == "TRIGGER_ATTR" && d.ItemName == "STATUS" {
		return SevP0
	}
	return ClassifySeverity(d.Key.Type, d.DetailKind, d.DiffAction, objStatus)
}
