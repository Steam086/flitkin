package ipc

import (
	"context"
	"os"
	"testing"
)

func TestQuitIdentifiesOnlyTheStoppedInstance(t *testing.T) {
	dir, err := os.MkdirTemp("", "fk-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	client, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	var previous string
	for i := 0; i < 2; i++ {
		l, err := Listen(dir)
		if err != nil {
			t.Fatal(err)
		}
		l.EnableRestart(func(context.Context) error { return nil })
		if got := client.QuitInstance(); got != previous || got == l.instance {
			t.Fatalf("unexpected quit on startup: %q", got)
		}
		if err := l.MarkQuit(); err != nil {
			t.Fatal(err)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		if got := client.QuitInstance(); got != l.instance {
			t.Fatalf("missing explicit quit: %q", got)
		}
		previous = l.instance
	}
}
