package casefile

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chains"
)

func exampleMovement() Movement {
	return Movement{Transfer: chains.Transfer{
		Chain: "base", TxID: "0x" + strings.Repeat("a", 64), EventID: "log:17",
		From: "0x" + strings.Repeat("1", 40), To: "0x" + strings.Repeat("2", 40),
		Amount: 0.1, AmountExact: "0.100000000000000001", Asset: "TEST", AssetID: "0x" + strings.Repeat("c", 40),
		Timestamp: 1000000,
	}}
}

func TestMovementAtomicCreateAndRetry(t *testing.T) {
	s := newStore(t)
	key, row := strings.Repeat("d", 32), exampleMovement()
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, id, err := s.CreateWithMovement("Investigation", key, row)
			if err != nil || len(c.Movements) != 1 || c.Movements[0].ID != id {
				t.Errorf("create: %v, %v", c, err)
			}
		}()
	}
	wg.Wait()
	cases, err := s.List()
	if err != nil || len(cases) != 1 || cases[0].Movements != 1 {
		t.Fatalf("stored cases: %v, %v", cases, err)
	}
	row.From, row.To = "", ""
	if _, _, err := s.CreateWithMovement("Bad", strings.Repeat("e", 32), row); err == nil {
		t.Fatal("empty endpoints accepted")
	}
	cases, _ = s.List()
	if len(cases) != 1 {
		t.Fatal("invalid movement created a case")
	}
}

func TestMovementIdentityAndRoundTrip(t *testing.T) {
	s := newStore(t)
	c, err := s.Create("old case", "", "")
	if err != nil {
		t.Fatal(err)
	}
	path, _ := s.file(c.ID)
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(doc, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "movements")
	doc, _ = json.Marshal(fields)
	if err := os.WriteFile(path, doc, 0600); err != nil {
		t.Fatal(err)
	}
	c, err = s.Get(c.ID)
	if err != nil || c.Movements == nil || len(c.Movements) != 0 {
		t.Fatal("old case migration failed", err)
	}
	row := exampleMovement()
	add := func(m Movement) string {
		t.Helper()
		var mid string
		c, mid, err = s.AddMovement(c.ID, m)
		if err != nil {
			t.Fatal(err)
		}
		return mid
	}
	original := add(row)
	row.TxID = strings.ToUpper(row.TxID)
	if add(row) != original || len(c.Movements) != 1 {
		t.Fatal("case-only hash change duplicated an event")
	}
	row.EventID = "log:18"
	if add(row) == original {
		t.Fatal("distinct log merged")
	}
	row.Chain = "ethereum"
	add(row)
	row.EventID, row.From = "", ""
	blankID := add(row)
	row.Occurrence = 1
	if add(row) != blankID {
		t.Fatal("occurrence default mismatch")
	}
	row.Occurrence = 2
	add(row)
	if len(c.Movements) != 5 {
		t.Fatalf("saved %d", len(c.Movements))
	}
	for _, format := range []string{FormatJSON, FormatCanvas, FormatMarkdown} {
		exp, err := Render(c, format)
		if err != nil || !strings.Contains(string(exp.Data), row.AmountExact) || !strings.Contains(string(exp.Data), "log:18") {
			t.Fatalf("%s export lost movement data: %v", format, err)
		}
	}
	copy, err := s.Import(*c)
	if err != nil || len(copy.Movements) != 5 || copy.Movements[0].ID != original {
		t.Fatal("import lost identity", err)
	}
	copy, err = s.RemoveMovement(copy.ID, original)
	if err != nil || len(copy.Movements) != 4 {
		t.Fatal("remove did not target exactly one movement", err)
	}
}

func TestCaseAddressMustMatchItsNetwork(t *testing.T) {
	s := newStore(t)
	c, err := s.Create("address checks", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const addr = "0x51E9d833Ecae4E8D9D8Be17300AEE6D3398C135D"
	if _, err := s.AddSubject(c.ID, Subject{Value: addr, Chain: "bitcoin"}); err == nil {
		t.Fatal("Bitcoin subject accepted an Ethereum address")
	}
	c, err = s.AddSubject(c.ID, Subject{Value: addr, Chain: "base"})
	if err != nil {
		t.Fatal(err)
	}
	other := "bitcoin"
	if _, err := s.UpdateSubject(c.ID, c.Subjects[0].ID, SubjectPatch{Chain: &other}); err == nil {
		t.Fatal("a network edit accepted an address from another family")
	}
	row := exampleMovement()
	row.From = "0x51e9d833Ecae4E8D9D8Be17300AEE6D3398C135D"
	if _, _, err := s.AddMovement(c.ID, row); err == nil {
		t.Fatal("movement normalized its mistyped endpoint before validation")
	}
	// Case files also preserve manual references to networks without a lookup adapter.
	value := "cosmos1" + strings.Repeat("x", 38)
	c, err = s.AddSubject(c.ID, Subject{Value: value, Chain: "cosmos"})
	if err != nil {
		t.Fatal(err)
	}
	imported, err := s.Import(*c)
	if err != nil || len(imported.Subjects) != 2 || imported.Subjects[1].Value != value || imported.Subjects[1].Chain != "cosmos" {
		t.Fatalf("manual network reference lost during import: %v %v", imported, err)
	}
}
