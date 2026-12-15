package importer

import (
	"bufio"
	"context"
	"database/sql"
	"embed"
	"fmt"
	"path"
	"strings"
)

//go:embed decks/*.txt
var deckFS embed.FS

// BuiltinDecks returns the decks shipped with the importer, by name: the file
// name without its extension. A deck is an ordered word list that a session
// can be limited to, such as "work" for the vocabulary of job listings.
func BuiltinDecks() (map[string]string, error) {
	entries, err := deckFS.ReadDir("decks")
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		raw, err := deckFS.ReadFile(path.Join("decks", e.Name()))
		if err != nil {
			return nil, err
		}
		out[strings.TrimSuffix(e.Name(), path.Ext(e.Name()))] = string(raw)
	}
	return out, nil
}

// DeckLine is one word of a deck file.
//
// A line is a spelling, optionally followed by a tab and a reading that picks
// one JMdict entry among several. A third, tab-separated field is a gloss: the
// line then describes a word of its own, for vocabulary JMdict does not have
// (much of the jargon of specs and incident reports), and the reading field
// may list several readings separated by commas.
type DeckLine struct {
	Section  string
	Surface  string
	Readings []string
	Gloss    string
}

// ParseDeck reads a deck file. Lines starting with "#" are comments, and
// "## name: ..." starts a section, recorded against the words below it.
func ParseDeck(text string) ([]DeckLine, error) {
	var out []DeckLine
	section := ""
	sc := bufio.NewScanner(strings.NewReader(text))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimRight(sc.Text(), " \r")
		switch {
		case strings.TrimSpace(line) == "":
			continue
		case strings.HasPrefix(line, "## "):
			section, _, _ = strings.Cut(strings.TrimPrefix(line, "## "), ":")
			section = strings.TrimSpace(section)
			continue
		case strings.HasPrefix(line, "#"):
			continue
		}

		fields := strings.Split(line, "\t")
		d := DeckLine{Section: section, Surface: strings.TrimSpace(fields[0])}
		if len(fields) > 1 {
			for _, r := range strings.Split(fields[1], ",") {
				if r = strings.TrimSpace(r); r != "" {
					d.Readings = append(d.Readings, r)
				}
			}
		}
		if len(fields) > 2 {
			d.Gloss = strings.TrimSpace(fields[2])
		}
		if len(fields) > 3 || d.Surface == "" || (d.Gloss != "" && len(d.Readings) == 0) {
			return nil, fmt.Errorf("deck line %d: want a spelling, an optional reading and an optional gloss, tab separated: %q", n, line)
		}
		out = append(out, d)
	}
	return out, sc.Err()
}

// DeckStats is what applying the decks did.
type DeckStats struct {
	Words      int      // deck lines that became a deck entry
	NewItems   int      // review items created because the word was not reviewable yet
	Custom     int      // of those, words JMdict does not have
	Skipped    int      // single-kanji spellings, which are kanji cards and not words
	Duplicates int      // lines naming an item an earlier line already did
	Unresolved []string // spellings found nowhere, with no gloss to make them from
}

// ApplyDecks (re)writes the deck tables of a built dictionary from the given
// deck texts, keyed by deck name.
//
// Every word of a deck must have a review item, so the ones below the build's
// commonness tier (much of the jargon in job listings is) get an item made
// here from their JMdict rows, exactly as a -tier 0 build would have made it.
// Lines with a gloss make an item of their own when JMdict has no such
// spelling. Items that already exist are reused untouched, so progress on them
// carries over and nothing else in the dictionary changes.
func ApplyDecks(ctx context.Context, db *sql.DB, decks map[string]string, logf func(string, ...any)) (DeckStats, error) {
	var stats DeckStats
	if logf == nil {
		logf = func(string, ...any) {}
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return stats, err
	}
	defer tx.Rollback()

	for _, q := range []string{deckSchema, `DELETE FROM deck_item`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return stats, fmt.Errorf("prepare deck table: %w", err)
		}
	}

	r, err := newDeckResolver(ctx, tx)
	if err != nil {
		return stats, err
	}
	defer r.close()

	ins, err := tx.PrepareContext(ctx,
		`INSERT OR IGNORE INTO deck_item (deck, item_key, rank, section) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return stats, err
	}
	defer ins.Close()

	for name, text := range decks {
		lines, err := ParseDeck(text)
		if err != nil {
			return stats, fmt.Errorf("deck %s: %w", name, err)
		}
		seen := map[string]bool{}
		for rank, d := range lines {
			key, outcome, err := r.resolve(ctx, d)
			if err != nil {
				return stats, fmt.Errorf("deck %s, %s: %w", name, d.Surface, err)
			}
			switch outcome {
			case deckSkipped:
				stats.Skipped++
				continue
			case deckUnresolved:
				stats.Unresolved = append(stats.Unresolved, d.Surface)
				continue
			case deckNewItem:
				stats.NewItems++
			case deckCustom:
				stats.NewItems++
				stats.Custom++
			}
			if seen[key] {
				stats.Duplicates++
				continue
			}
			seen[key] = true
			if _, err := ins.ExecContext(ctx, name, key, rank, d.Section); err != nil {
				return stats, fmt.Errorf("deck %s, %s: %w", name, d.Surface, err)
			}
			stats.Words++
		}
		logf("deck %s: %d words", name, len(seen))
	}

	if err := tx.Commit(); err != nil {
		return stats, err
	}
	return stats, nil
}

// deckSchema is the deck table, repeated from dict.sql so decks can be added
// to a dictionary built before they existed.
const deckSchema = `CREATE TABLE IF NOT EXISTS deck_item (
    deck     TEXT    NOT NULL,
    item_key TEXT    NOT NULL,
    rank     INTEGER NOT NULL,
    section  TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (deck, item_key)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS deck_item_by_rank ON deck_item (deck, rank);
CREATE INDEX IF NOT EXISTS deck_item_by_key ON deck_item (item_key)`

type deckOutcome int

const (
	deckExisting deckOutcome = iota
	deckNewItem
	deckCustom
	deckSkipped
	deckUnresolved
)

// deckResolver turns deck lines into item keys against one dictionary.
type deckResolver struct {
	tx      *sql.Tx
	grades  map[rune]int
	joyo    map[rune]bool
	insItem *sql.Stmt
}

func newDeckResolver(ctx context.Context, tx *sql.Tx) (*deckResolver, error) {
	r := &deckResolver{tx: tx, grades: map[rune]int{}, joyo: map[rune]bool{}}
	rows, err := tx.QueryContext(ctx, `SELECT id, coalesce(grade, 0) FROM kanji`)
	if err != nil {
		return nil, fmt.Errorf("load kanji grades: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var g int
		if err := rows.Scan(&id, &g); err != nil {
			return nil, err
		}
		r.grades[rune(id)] = g
		if (g >= 1 && g <= 6) || g == 8 {
			r.joyo[rune(id)] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	r.insItem, err = prepareItemInsert(ctx, tx)
	return r, err
}

func (r *deckResolver) close() { r.insItem.Close() }

// singleKanji reports a spelling that is one joyo kanji alone: its readings
// live on the kanji's card, so it gets no word card.
func (r *deckResolver) singleKanji(s string) bool {
	rs := []rune(s)
	return len(rs) == 1 && r.joyo[rs[0]]
}

func (r *deckResolver) resolve(ctx context.Context, d DeckLine) (string, deckOutcome, error) {
	if r.singleKanji(d.Surface) {
		return "", deckSkipped, nil
	}
	surface, err := r.preferredSurface(ctx, d.Surface)
	if err != nil {
		return "", 0, err
	}
	if surface == "" {
		if d.Gloss == "" {
			return "", deckUnresolved, nil
		}
		return r.custom(ctx, d)
	}

	if r.singleKanji(surface) {
		return "", deckSkipped, nil
	}

	var key string
	err = r.tx.QueryRowContext(ctx,
		`SELECT key FROM item WHERE kind = 'word' AND prompt = ? ORDER BY key LIMIT 1`, surface).Scan(&key)
	switch {
	case err == nil:
		return key, deckExisting, nil
	case err != sql.ErrNoRows:
		return "", 0, err
	}

	words, err := r.wordsSpelled(ctx, surface, d.Readings)
	if err != nil {
		return "", 0, err
	}
	if len(words) == 0 {
		// A reading that matches none of the entries: fall back to a word of
		// its own if the line brought a gloss, else report it.
		if d.Gloss != "" {
			return r.custom(ctx, d)
		}
		return "", deckUnresolved, nil
	}
	w := MergeHomographs(words)[0]
	runes := KanjiRunes(w.Surface)
	ok, err := insertWordItem(ctx, r.insItem, w, len(runes), maxGradeOf(r.grades, runes))
	if err != nil || !ok {
		return "", deckUnresolved, err
	}
	return wordKey(w.Seq), deckNewItem, nil
}

// preferredSurface maps a spelling to the one its review item is shown under:
// itself when it is an entry's main spelling, else the main spelling of the
// most common entry listing it as an alternative. Empty if JMdict has neither.
func (r *deckResolver) preferredSurface(ctx context.Context, s string) (string, error) {
	var found string
	err := r.tx.QueryRowContext(ctx, `SELECT surface FROM word WHERE surface = ? LIMIT 1`, s).Scan(&found)
	switch {
	case err == nil:
		return found, nil
	case err != sql.ErrNoRows:
		return "", err
	}

	rows, err := r.tx.QueryContext(ctx, `
		SELECT surface, alt_surfaces FROM word
		WHERE alt_surfaces LIKE '%' || ? || '%'
		ORDER BY common DESC, freq_rank`, s)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var surface, alts string
		if err := rows.Scan(&surface, &alts); err != nil {
			return "", err
		}
		for _, a := range strings.Split(alts, "\n") {
			if a == s {
				return surface, nil
			}
		}
	}
	return "", rows.Err()
}

// wordsSpelled loads the JMdict entries whose main spelling is surface, as
// Words ready for MergeHomographs. With readings given, only entries having one
// of them qualify.
func (r *deckResolver) wordsSpelled(ctx context.Context, surface string, readings []string) ([]Word, error) {
	rows, err := r.tx.QueryContext(ctx, `
		SELECT id, reading, glosses, common, freq_rank FROM word WHERE surface = ?`, surface)
	if err != nil {
		return nil, err
	}
	var words []Word
	for rows.Next() {
		w := Word{Surface: surface}
		var glosses string
		if err := rows.Scan(&w.Seq, &w.Reading, &glosses, &w.Common, &w.FreqRank); err != nil {
			rows.Close()
			return nil, err
		}
		if glosses != "" {
			w.Glosses = strings.Split(glosses, "\n")
		}
		words = append(words, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	want := map[string]bool{}
	for _, rd := range readings {
		want[rd] = true
	}
	out := words[:0]
	for _, w := range words {
		rs, err := r.readings(ctx, w.Seq, w.Reading)
		if err != nil {
			return nil, err
		}
		w.Readings = rs
		if len(want) > 0 && !anyIn(rs, want) {
			continue
		}
		out = append(out, w)
	}
	return out, nil
}

func (r *deckResolver) readings(ctx context.Context, seq int64, primary string) ([]string, error) {
	rows, err := r.tx.QueryContext(ctx, `SELECT reading FROM word_reading WHERE word_id = ?`, seq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{primary}
	for rows.Next() {
		var rd string
		if err := rows.Scan(&rd); err != nil {
			return nil, err
		}
		if rd != primary {
			out = append(out, rd)
		}
	}
	return out, rows.Err()
}

// custom makes an item for a word JMdict does not have, keyed by its spelling.
func (r *deckResolver) custom(ctx context.Context, d DeckLine) (string, deckOutcome, error) {
	w := Word{
		Surface:  d.Surface,
		Reading:  d.Readings[0],
		Readings: d.Readings,
		Glosses:  []string{d.Gloss},
		FreqRank: unrankedFreq,
	}
	runes := KanjiRunes(w.Surface)
	key := customWordKey(d.Surface)
	ok, err := insertItem(ctx, r.insItem, key, 0, w, len(runes), maxGradeOf(r.grades, runes))
	if err != nil || !ok {
		return "", deckUnresolved, err
	}
	return key, deckCustom, nil
}

// customWordKey keys a deck word that has no JMdict entry. It still starts
// with "w:", so everything that tells words from kanji by key prefix treats it
// as the word it is.
func customWordKey(surface string) string { return "w:x:" + surface }

func anyIn(list []string, set map[string]bool) bool {
	for _, s := range list {
		if set[s] {
			return true
		}
	}
	return false
}
