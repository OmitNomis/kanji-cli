package review

import (
	"context"
	"testing"
	"time"
)

// A compounds-only session is for the reviewer who reads the kanji but not the
// words built from them: kanji reviews wait, and no new kanji are introduced,
// whatever the budget says.
func TestWordsOnlyLeavesKanjiOut(t *testing.T) {
	ctx := context.Background()
	s := fixture(t)

	cfg := testConfig()
	cfg.NewKanji = 2
	sess, err := Begin(ctx, s, exact, cfg, now)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	for _, reading := range []string{"nichi", "hon"} {
		if _, err := sess.Answer(ctx, reading, time.Second, now); err != nil {
			t.Fatalf("Answer %s: %v", reading, err)
		}
	}

	// 日 and 本 are in the queue and 語 is still new, so an ordinary cram
	// would ask all three kinds of thing. Compounds only asks just 日本.
	cfg.Pace = Cram
	cfg.NewKanji = 3
	cfg.NewWords = 5
	cfg.WordsOnly = true
	words, err := Begin(ctx, s, exact, cfg, now)
	if err != nil {
		t.Fatalf("Begin words: %v", err)
	}
	got := promptsOf(queueOf(words))
	if len(got) != 1 || got[0] != "日本" {
		t.Fatalf("compounds-only queue = %v, want just 日本", got)
	}

	// The kanji were only set aside: an ordinary cram still has them.
	cfg.WordsOnly = false
	cfg.NewKanji = 0
	cfg.NewWords = 0
	all, err := Begin(ctx, s, exact, cfg, now)
	if err != nil {
		t.Fatalf("Begin all: %v", err)
	}
	if n := len(queueOf(all)); n != 2 {
		t.Fatalf("ordinary cram has %d cards %v, want 日 and 本", n, promptsOf(queueOf(all)))
	}
}

// Reviews of compounds that are already in the queue come round in a
// compounds-only session, and kanji reviews due at the same time do not.
func TestWordsOnlyAsksDueCompounds(t *testing.T) {
	ctx := context.Background()
	s := fixture(t)

	answer := func(sess *Session, reading string) {
		t.Helper()
		if _, err := sess.Answer(ctx, reading, time.Second, now); err != nil {
			t.Fatalf("Answer %s: %v", reading, err)
		}
	}

	cfg := testConfig()
	cfg.NewKanji = 2
	kanji, err := Begin(ctx, s, exact, cfg, now)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	answer(kanji, "nichi")
	answer(kanji, "hon")

	// With 日 and 本 past the gate, a compounds-only session introduces 日本.
	cfg = testConfig()
	cfg.NewWords = 1
	cfg.WordsOnly = true
	intro, err := Begin(ctx, s, exact, cfg, now)
	if err != nil {
		t.Fatalf("Begin intro: %v", err)
	}
	if got := promptsOf(queueOf(intro)); len(got) != 1 || got[0] != "日本" {
		t.Fatalf("intro queue = %v, want just 日本", got)
	}
	answer(intro, "nihon")

	// A month on, 日, 本 and 日本 are all due. Only the compound is asked.
	later := now.Add(30 * 24 * time.Hour)
	cfg.NewWords = 0
	sess, err := Begin(ctx, s, exact, cfg, later)
	if err != nil {
		t.Fatalf("Begin words: %v", err)
	}
	if got := promptsOf(queueOf(sess)); len(got) != 1 || got[0] != "日本" {
		t.Fatalf("compounds-only queue = %v, want just 日本", got)
	}

	cfg.WordsOnly = false
	cfg.NewKanji = 0
	every, err := Begin(ctx, s, exact, cfg, later)
	if err != nil {
		t.Fatalf("Begin all: %v", err)
	}
	if n := len(queueOf(every)); n != 3 {
		t.Fatalf("ordinary queue = %v, want 日, 本 and 日本", promptsOf(queueOf(every)))
	}
}
