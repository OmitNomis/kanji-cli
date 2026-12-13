package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/OmitNomis/cli-kanji/internal/srs"
)

var jst = time.FixedZone("JST", 9*3600)

// backlog makes n overdue cards: levels cycle 7..0 so the input is not
// already in dealing order, and each card is a minute more overdue than the
// last.
func backlog(n int, now time.Time) []BacklogCard {
	out := make([]BacklogCard, n)
	for i := range out {
		out[i] = BacklogCard{
			Key:   fmt.Sprintf("k%04d", i),
			Level: 7 - i%8,
			Due:   now.Add(-time.Duration(i+1) * time.Minute),
		}
	}
	return out
}

func TestSpreadKeepsAFewAndDealsTheRestFromTomorrow(t *testing.T) {
	now := time.Date(2026, 12, 14, 8, 35, 0, 0, jst)
	cards := backlog(1133, now)
	plan := PlanSpread(cards, now, 20)

	if len(plan.Keep) != SpreadKeep || len(plan.Moves) != 1133-SpreadKeep {
		t.Fatalf("keep %d, moves %d", len(plan.Keep), len(plan.Moves))
	}
	if plan.Days != 20 || plan.PerDay != 57 {
		t.Fatalf("days %d per day %d, want 20 and 57", plan.Days, plan.PerDay)
	}

	perDate := map[string]int{}
	for _, mv := range plan.Moves {
		perDate[mv.To.Format("2006-01-02")]++
	}
	if len(perDate) != 20 {
		t.Fatalf("%d dates used, want 20", len(perDate))
	}
	for date, n := range perDate {
		if n != 56 && n != 57 {
			t.Errorf("%s gets %d cards, want 56 or 57", date, n)
		}
	}

	// The same shape as the backlog flattened by hand on 2026-12-14: 12-15 to
	// 01-03, fourteen minutes apart from 08:00, so a 57-card day ends at 21:04
	// and the last day, one of the 56-card ones, at 20:50.
	if got := plan.First.Format("01-02 15:04"); got != "12-15 08:00" {
		t.Errorf("first move %s, want 12-15 08:00", got)
	}
	if got := plan.Last.Format("01-02 15:04"); got != "01-03 20:50" {
		t.Errorf("last move %s, want 01-03 20:50", got)
	}
	if got := plan.Moves[56*20].To.Format("01-02 15:04"); got != "12-15 21:04" {
		t.Errorf("57th card of the first day lands %s, want 12-15 21:04", got)
	}
	if gap := plan.Moves[20].To.Sub(plan.Moves[0].To); gap != 14*time.Minute {
		t.Errorf("cards in a day are %v apart, want 14m", gap)
	}
}

func TestSpreadDealsInTheOrderItIsGiven(t *testing.T) {
	now := time.Date(2026, 12, 14, 8, 35, 0, 0, jst)
	cards := backlog(10, now)
	plan := PlanSpread(cards, now, 3)

	for i, mv := range plan.Moves {
		if mv.Key != cards[SpreadKeep+i].Key {
			t.Fatalf("move %d is %s, want %s", i, mv.Key, cards[SpreadKeep+i].Key)
		}
	}
	// Round-robin: the first card of each day is one of the first three dealt.
	for i := 0; i < 3; i++ {
		if plan.Moves[i].To.Hour() != 8 || plan.Moves[i].To.Minute() != 0 {
			t.Errorf("move %d lands at %s, want 08:00", i, plan.Moves[i].To.Format("15:04"))
		}
	}
}

func TestSpreadPicksTheDaysWhenNotTold(t *testing.T) {
	now := time.Date(2026, 12, 14, 23, 50, 0, 0, jst)
	plan := PlanSpread(backlog(SpreadKeep+121, now), now, 0)
	if plan.Days != 3 || plan.PerDay > SpreadPerDay {
		t.Errorf("days %d per day %d, want 3 days of at most %d", plan.Days, plan.PerDay, SpreadPerDay)
	}
	if got := plan.First.Format("01-02"); got != "12-15" {
		t.Errorf("first day %s, want 12-15 (the next calendar day)", got)
	}
}

func TestSpreadSpanWording(t *testing.T) {
	now := time.Date(2026, 12, 14, 13, 30, 0, 0, jst)
	if got := SpreadSpan(PlanSpread(backlog(56, now), now, 0)); got != "to 12-15" {
		t.Errorf("one day: %q", got)
	}
	if got := SpreadSpan(PlanSpread(backlog(1133, now), now, 20)); got != "over 20 days, 12-15 to 01-03" {
		t.Errorf("twenty days: %q", got)
	}
}

func TestSpreadWithNothingBeyondTheKeep(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, jst)
	plan := PlanSpread(backlog(2, now), now, 0)
	if len(plan.Keep) != 2 || len(plan.Moves) != 0 || plan.Days != 0 {
		t.Errorf("got keep %d moves %d days %d", len(plan.Keep), len(plan.Moves), plan.Days)
	}
}

func TestSpreadNeverUsesMoreDaysThanCards(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, jst)
	plan := PlanSpread(backlog(SpreadKeep+2, now), now, 30)
	if plan.Days != 2 {
		t.Errorf("days %d, want 2", plan.Days)
	}
}

func TestApplySpreadMovesOnlyDueTimes(t *testing.T) {
	s := fixture(t)
	ctx := context.Background()
	now := testNow.In(jst)

	for i, key := range []string{"k:日", "k:本", "k:語", "w:1", "w:2"} {
		st := srs.State{Level: i, DueAt: now.Add(-time.Duration(i+1) * time.Hour), AddedAt: now.AddDate(0, 0, -30),
			Reps: 4, Streak: 2, BestStreak: 3, Correct: 3, Incorrect: 1}
		if err := s.Save(ctx, key, st); err != nil {
			t.Fatal(err)
		}
	}

	cards, err := s.Backlog(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 5 || cards[0].Key != "k:日" || cards[4].Key != "w:2" {
		t.Fatalf("backlog not weakest first: %+v", cards)
	}

	plan := PlanSpread(cards, now, 2)

	// One card is answered between the plan and the apply; it must keep the
	// due time that answer gave it.
	answered := plan.Moves[0].Key
	later := now.Add(48 * time.Hour)
	rec, err := s.Record(ctx, answered)
	if err != nil {
		t.Fatal(err)
	}
	st := rec.State
	st.DueAt = later
	if err := s.Save(ctx, answered, st); err != nil {
		t.Fatal(err)
	}

	moved, err := s.ApplySpread(ctx, plan.Moves)
	if err != nil {
		t.Fatal(err)
	}
	if moved != len(plan.Moves)-1 {
		t.Errorf("moved %d, want %d", moved, len(plan.Moves)-1)
	}

	for _, mv := range plan.Moves {
		rec, err := s.Record(ctx, mv.Key)
		if err != nil {
			t.Fatal(err)
		}
		want := mv.To
		if mv.Key == answered {
			want = later
		}
		if !rec.State.DueAt.Equal(want) {
			t.Errorf("%s due %v, want %v", mv.Key, rec.State.DueAt, want)
		}
		if rec.State.Level != mv.Level || rec.State.Streak != 2 || rec.State.Reps != 4 || rec.State.Incorrect != 1 {
			t.Errorf("%s state changed beyond the due time: %+v", mv.Key, rec.State)
		}
	}
}

func TestBackupProgressWritesACopy(t *testing.T) {
	s := fixture(t)
	ctx := context.Background()
	if err := s.Save(ctx, "k:日", srs.State{Level: 2, DueAt: testNow, AddedAt: testNow}); err != nil {
		t.Fatal(err)
	}
	path, err := s.BackupProgress(ctx, testNow, "spread")
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() == 0 {
		t.Fatalf("backup %s: %v", path, err)
	}
}
