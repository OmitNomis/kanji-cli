package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/OmitNomis/cli-kanji/internal/srs"
	"github.com/OmitNomis/cli-kanji/internal/store"
)

// /spread shows the plan and moves nothing; /spread yes moves all but the few
// kept; a session in progress has to end first.
func TestSpreadPreviewsThenMoves(t *testing.T) {
	ctx := context.Background()
	b, rec := harness(t)
	last := func() string { return rec.messages[len(rec.messages)-1].text }

	overdue := time.Now().Add(-48 * time.Hour)
	for i := 0; i < 10; i++ {
		st := srs.State{Level: i % 4, DueAt: overdue.Add(time.Duration(i) * time.Minute), AddedAt: overdue}
		if err := b.store.Save(ctx, fmt.Sprintf("x:%d", i), st); err != nil {
			t.Fatal(err)
		}
	}

	b.handle(ctx, update(mine, "/spread"))
	for _, want := range []string{"10 reviews due", "keep 3", "/spread yes"} {
		if !strings.Contains(last(), want) {
			t.Errorf("/spread preview is missing %q:\n%s", want, last())
		}
	}
	if bl, _ := b.store.Backlog(ctx, time.Now()); len(bl) != 10 {
		t.Fatalf("the preview moved cards: %d still due, want 10", len(bl))
	}

	b.handle(ctx, update(mine, "/spread 2 yes"))
	if !strings.Contains(last(), "moved 7") {
		t.Errorf("/spread 2 yes: %q", last())
	}
	if bl, _ := b.store.Backlog(ctx, time.Now()); len(bl) != store.SpreadKeep {
		t.Errorf("%d still due after the spread, want %d", len(bl), store.SpreadKeep)
	}

	b.handle(ctx, update(mine, "/spread"))
	if !strings.Contains(last(), "nothing to spread") {
		t.Errorf("/spread with only the kept cards: %q", last())
	}

	b.handle(ctx, update(mine, "/spread soon"))
	if !strings.Contains(last(), "/spread 20") {
		t.Errorf("/spread with a bad argument: %q", last())
	}

	b.handle(ctx, update(mine, "/review"))
	b.handle(ctx, update(mine, "/spread yes"))
	if !strings.Contains(last(), "finish the session first") {
		t.Errorf("/spread mid-session: %q", last())
	}
}
