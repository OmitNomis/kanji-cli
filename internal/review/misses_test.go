package review

import (
	"context"
	"slices"
	"testing"
	"time"
)

// missesFixture saves 日, 本 and 語 and logs answers for them on three active
// days with a gap of skipped days between: 日 missed on the oldest day, 本
// missed on the middle one, 語 only ever answered right.
func missesFixture(t *testing.T) func(days int) []string {
	t.Helper()
	ctx := context.Background()
	s := fixture(t)

	for _, k := range []string{"k:日", "k:本", "k:語"} {
		if err := s.Save(ctx, k, exact.Introduce(now.AddDate(0, 0, -30))); err != nil {
			t.Fatal(err)
		}
	}
	log := func(key string, correct bool, at time.Time) {
		if _, err := s.LogAnswer(ctx, key, "x", correct, 1, 1, at, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	log("k:日", false, now.AddDate(0, 0, -20)) // oldest active day
	log("k:本", false, now.AddDate(0, 0, -10)) // a week of nothing in between
	log("k:語", true, now.AddDate(0, 0, -10))
	log("k:語", true, now.Add(-time.Hour)) // today

	quiz := func(days int) []string {
		cfg := testConfig()
		cfg.Pace = Misses
		cfg.MissDays = days
		sess, err := Begin(ctx, s, exact, cfg, now)
		if err != nil {
			t.Fatalf("Begin: %v", err)
		}
		got := promptsOf(queueOf(sess))
		slices.Sort(got)
		return got
	}
	return quiz
}

// The window counts days with answers, not calendar days, and asks only what
// was missed in it: nothing due, nothing new.
func TestMissesCountsActiveDays(t *testing.T) {
	quiz := missesFixture(t)

	if got := quiz(1); len(got) != 0 {
		t.Errorf("1 active day = %v, want nothing (today had no misses)", got)
	}
	if got := quiz(2); !equalStrings(got, []string{"本"}) {
		t.Errorf("2 active days = %v, want [本]", got)
	}
	// Three active days reach back twenty calendar days.
	if got := quiz(7); !equalStrings(got, []string{"日", "本"}) {
		t.Errorf("7 active days = %v, want [日 本]", got)
	}
}

// A quiz answer changes nothing: no state, no log, wrong or right, and undo
// still works without touching the store.
func TestMissesSavesNothing(t *testing.T) {
	ctx := context.Background()
	s := fixture(t)

	before := exact.Introduce(now.AddDate(0, 0, -5))
	before.Level = 3
	if err := s.Save(ctx, "k:日", before); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LogAnswer(ctx, "k:日", "x", false, 3, 2, now.Add(-time.Hour), time.Second); err != nil {
		t.Fatal(err)
	}
	countLog := func() int {
		var n int
		if err := s.DB().QueryRowContext(ctx, `SELECT count(*) FROM answer_log`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	logged := countLog()

	cfg := testConfig()
	cfg.Pace = Misses
	sess, err := Begin(ctx, s, exact, cfg, now)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if sess.Total() != 1 {
		t.Fatalf("queue = %v, want just 日", promptsOf(queueOf(sess)))
	}

	res, err := sess.Answer(ctx, "ほん", time.Second, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Correct || !res.Practice || res.After != res.Before {
		t.Errorf("wrong answer: correct=%v practice=%v after=%+v before=%+v", res.Correct, res.Practice, res.After, res.Before)
	}
	if !res.Requeued {
		t.Error("a miss in a quiz should still come back later in the session")
	}
	if _, err := sess.Undo(ctx); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if res, err = sess.Answer(ctx, "にち", time.Second, now); err != nil || !res.Correct {
		t.Fatalf("right answer: %+v, %v", res, err)
	}

	due, err := s.Due(ctx, now.AddDate(1, 0, 0), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].State.Level != before.Level || !due[0].State.DueAt.Equal(before.DueAt) || due[0].State.Reps != before.Reps {
		t.Errorf("saved state = %+v, want unchanged %+v", due, before)
	}
	if got := countLog(); got != logged {
		t.Errorf("answer_log grew from %d to %d", logged, got)
	}
}
