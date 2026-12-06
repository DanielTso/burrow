package store

import (
	"strings"
	"time"
)

// HitStart and HitEnd mark the matched words in Hit.Snippet.
const HitStart, HitEnd = "\x02", "\x03"

// Hit is one chat that matched a search, with a snippet of the best match.
type Hit struct {
	Session Session
	Snippet string
}

// Search finds chats whose user or assistant messages hold all the words
// (stemmed, so "crash" finds "crashed"). Each word is matched literally,
// never as FTS5 syntax. Hits are best match first, one per chat, at most limit.
func (s *Store) Search(words []string, limit int) ([]Hit, error) {
	return s.search(words, limit, false)
}

// SearchAsYouType is Search with the last word matched as a prefix, for a
// search box that updates while the word is still being typed.
func (s *Store) SearchAsYouType(words []string, limit int) ([]Hit, error) {
	return s.search(words, limit, true)
}

func (s *Store) search(words []string, limit int, prefixLast bool) ([]Hit, error) {
	var q []string
	for _, w := range words {
		q = append(q, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
	}
	if prefixLast && len(q) > 0 {
		q[len(q)-1] += "*"
	}
	if len(q) == 0 || limit <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT s.id, s.title, s.model, s.created_at, s.updated_at,
		(SELECT COUNT(*) FROM messages c WHERE c.session_id = s.id),
		snippet(messages_fts, 0, ?, ?, '…', 12)
		FROM messages_fts JOIN messages m ON m.id = messages_fts.rowid JOIN sessions s ON s.id = m.session_id
		WHERE messages_fts MATCH ? AND m.role IN ('user', 'assistant')
		ORDER BY bm25(messages_fts), s.updated_at DESC`, HitStart, HitEnd, strings.Join(q, " "))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hit
	seen := map[string]bool{}
	for rows.Next() && len(out) < limit {
		var h Hit
		var c, u int64
		x := &h.Session
		if err := rows.Scan(&x.ID, &x.Title, &x.Model, &c, &u, &x.Count, &h.Snippet); err != nil {
			return nil, err
		}
		if seen[x.ID] {
			continue
		}
		seen[x.ID] = true
		x.Created, x.Updated = time.UnixMilli(c), time.UnixMilli(u)
		out = append(out, h)
	}
	return out, rows.Err()
}
