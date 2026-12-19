package normalize

import "testing"

func TestNormalizeSourceLineEndingsAndTrailingSpaces(t *testing.T) {
	a := "\r\n  SELECT ID, NAME  \t\r\n  FROM LOT   \r\n\r\n"
	b := "  SELECT ID, NAME\n  FROM LOT\n"
	gotA := NormalizeSourceText(a, nil, false, false)
	gotB := NormalizeSourceText(b, nil, false, false)
	if gotA != gotB {
		t.Fatalf("mismatch:\nA=%q\nB=%q", gotA, gotB)
	}
	want := "  SELECT ID, NAME\n  FROM LOT"
	if gotA != want {
		t.Fatalf("got %q, want %q", gotA, want)
	}
}

func TestReplaceOwnerIdentifierBoundaries(t *testing.T) {
	aliases := map[string]string{
		"F12SAR": "SAR",
		"CIM":    "CIM", // same name -> should NOT become {{OWNER:CIM}}
	}
	in := `SELECT * FROM F12SAR.LOT JOIN "F12SAR".STEP ON CIM.STEP.ID = F12SAR.LOT.ID WHERE NOTE = 'F12SAR' AND CODE = 'F12SAR_LOG' AND MY_F12SAR = 1 AND F12SAR_BAK.X = 2`
	got := NormalizeSourceText(in, aliases, true, false)
	want := `SELECT * FROM {{OWNER:SAR}}.LOT JOIN "{{OWNER:SAR}}".STEP ON CIM.STEP.ID = {{OWNER:SAR}}.LOT.ID WHERE NOTE = 'F12SAR' AND CODE = 'F12SAR_LOG' AND MY_F12SAR = 1 AND F12SAR_BAK.X = 2`
	if got != want {
		t.Fatalf("boundary replacement mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}
