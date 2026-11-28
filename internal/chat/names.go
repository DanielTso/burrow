package chat

import (
	"errors"
	"fmt"
	"strings"

	"burrow/internal/dmr"
)

var (
	ErrNoModel        = errors.New("no local model")
	ErrAmbiguousModel = errors.New("ambiguous model name")
)

type matchError struct {
	msg  string
	kind error
}

func (e *matchError) Error() string { return e.msg }
func (e *matchError) Unwrap() error { return e.kind }

func hasTag(ref string) bool { return strings.LastIndex(ref, ":") > strings.LastIndex(ref, "/") }

// NormalizeRef is the canonical form of a model reference: lowercase, no
// "docker.io/", an "ai/" namespace when none is given, ":latest" when no tag.
func NormalizeRef(ref string) string {
	r := strings.ToLower(strings.TrimSpace(ref))
	r = strings.TrimPrefix(r, "docker.io/")
	if !strings.Contains(r, "/") {
		r = "ai/" + r
	}
	if !hasTag(r) {
		r += ":latest"
	}
	return r
}

// ShortName drops "docker.io/" and the namespace:
// "docker.io/ai/qwen3:4b-instruct-2507" -> "qwen3:4b-instruct-2507".
func ShortName(ref string) string {
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		return ref[i+1:]
	}
	return ref
}

// Match finds the local model a user means by name: the exact reference,
// then the same repository with any tag, then the short name. When several
// remain, the ":latest" one wins; otherwise the name is ambiguous.
func Match(models []dmr.Model, name string) (dmr.Model, error) {
	name = strings.TrimSpace(name)
	n := NormalizeRef(name)
	for _, m := range models {
		if NormalizeRef(m.ID) == n {
			return m, nil
		}
	}
	if !hasTag(name) {
		var same []dmr.Model
		for _, m := range models {
			if untagged(NormalizeRef(m.ID)) == untagged(n) {
				same = append(same, m)
			}
		}
		if len(same) > 0 {
			return pick(same, name)
		}
	}
	short := strings.ToLower(ShortName(name))
	var hits []dmr.Model
	for _, m := range models {
		ms := strings.ToLower(ShortName(m.ID))
		if ms == short || (!hasTag(short) && untagged(ms) == short) {
			hits = append(hits, m)
		}
	}
	if len(hits) > 0 {
		return pick(hits, name)
	}
	return dmr.Model{}, &matchError{fmt.Sprintf("no local model %q — see /models, or /pull %s", name, name), ErrNoModel}
}

func pick(ms []dmr.Model, name string) (dmr.Model, error) {
	if len(ms) == 1 {
		return ms[0], nil
	}
	var names []string
	for _, m := range ms {
		if strings.HasSuffix(NormalizeRef(m.ID), ":latest") {
			return m, nil
		}
		names = append(names, ShortName(m.ID))
	}
	return dmr.Model{}, &matchError{fmt.Sprintf("%q matches %s — say which", name, strings.Join(names, ", ")), ErrAmbiguousModel}
}
