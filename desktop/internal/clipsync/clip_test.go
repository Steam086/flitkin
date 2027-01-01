package clipsync

import (
	"bytes"
	"testing"
)

func offer(pin string, seq uint64, born int64) Candidate {
	return Candidate{pin, NewSlot(Key{1, seq}, Text, born, []byte(pin)).Offer(Notify, 0, born, true), born}
}
func TestLedger(t *testing.T) {
	var l Ledger
	a, b := offer("a", 7, 100), offer("b", 8, 10100)
	if got, ok := l.Choose([]Candidate{b}, 10200, false); !ok || got.Pin != "b" {
		t.Fatal("newest missing")
	}
	if _, ok := l.Choose([]Candidate{a, b}, 10300, false); ok || l.Seen["a"].Seq != 7 {
		t.Fatal("late old response overwrote B")
	}
	if got, ok := l.Choose([]Candidate{a, b}, 150000, true); !ok || got.Pin != "b" {
		t.Fatal("manual pull blocked by cursor or automatic TTL")
	}
	if _, ok := l.Choose([]Candidate{a, b}, 610100, true); ok {
		t.Fatal("retained expired payload")
	}
	b.Epoch = 2
	b.Seq = 1
	b.Born = 160000
	if _, ok := l.Choose([]Candidate{b}, 160010, false); !ok {
		t.Fatal("epoch reset ignored")
	}
	l.Observe(170000)
	if _, ok := l.Choose([]Candidate{offer("other", 9, 169999)}, 171000, false); ok {
		t.Fatal("overwrote newer local copy")
	}
}
func TestLedgerTieCannotSelectOlderThanLocal(t *testing.T) {
	var l Ledger
	l.Observe(500)
	items := []Candidate{offer("a", 1, 490), offer("b", 1, 510)}
	if got, ok := l.Choose(items, 600, false); !ok || got.Pin != "b" || len(l.Seen) != 2 {
		t.Fatalf("tie selected stale copy or skipped cursor: %v %v", got.Pin, l.Seen)
	}
}
func TestTieBandAndTTL(t *testing.T) {
	for _, items := range [][]Candidate{
		{offer("c", 1, 500), offer("b", 1, 410), offer("a", 1, 320)},
		{offer("a", 1, 320), offer("b", 1, 410), offer("c", 1, 500)},
	} {
		var l Ledger
		got, ok := l.Choose(items, 501, false)
		if !ok || got.Pin != "b" || len(l.Seen) != 3 {
			t.Fatalf("tie or cursors: %v %v", got.Pin, l.Seen)
		}
		if _, ok = l.Choose(items, 502, false); ok {
			t.Fatal("reused loser")
		}
		if _, ok = l.Choose([]Candidate{offer("d", 1, 700)}, Automatic+700, false); ok {
			t.Fatal("expired after sleep")
		}
	}
}
func TestWireValidation(t *testing.T) {
	for _, n := range []int{1, Inline - 1, Inline, Limit} {
		slot := NewSlot(Key{12, 42}, Text, 1, bytes.Repeat([]byte("A"), n))
		for _, op := range []byte{Notify, Selected, Data} {
			f := slot.Offer(op, 7, 900, op == Notify)
			var b bytes.Buffer
			if err := f.Write(&b); err != nil {
				t.Fatal(err)
			}
			raw := bytes.Clone(b.Bytes())
			got, err := Read(&b)
			if err != nil || got.Meta != f.Meta || got.ID != 7 || got.Age != 899 || (len(got.Body) > 0) != (op == Data || op == Notify && n < Inline) {
				t.Fatalf("bad wire: %d/%d %v", op, n, err)
			}
			raw[len(raw)-1] ^= 1
			if _, err := Read(bytes.NewReader(raw)); err == nil {
				t.Fatal("invalid frame accepted")
			}
		}
	}
	for _, body := range [][]byte{{0xff}, nil, []byte(" "), {0, 1}} {
		if Content(Text, body) {
			t.Fatal("invalid text")
		}
	}
}

func TestEncodingByte(t *testing.T) {
	var b bytes.Buffer
	f := offer("sample", 1, 1).Frame
	if err := f.Write(&b); err != nil || b.Len() != 75+len(f.Body) || b.Bytes()[2] != 1 {
		t.Fatal(err, b.Len())
	}
	b.Bytes()[2] = 3
	if _, err := Read(&b); err != ErrFrame {
		t.Fatal(err)
	}
}
