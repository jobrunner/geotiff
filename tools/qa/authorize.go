package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Review is one pull request review in the format of the REST endpoint
// GET /repos/{owner}/{repo}/pulls/{number}/reviews.
type Review struct {
	User struct {
		Login string `json:"login"`
	} `json:"user"`
	State       string    `json:"state"`
	CommitID    string    `json:"commit_id"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// ParseReviews reads either a flat JSON array of reviews or an array of
// arrays, which is what gh api --paginate --slurp prints, and returns the
// reviews in input order.
func ParseReviews(r io.Reader) ([]Review, error) {
	var items []json.RawMessage
	dec := json.NewDecoder(r)
	if err := dec.Decode(&items); err != nil {
		return nil, fmt.Errorf("reviews: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("reviews: trailing data after the JSON value (use gh api --paginate --slurp)")
	}
	out := []Review{}
	one := func(raw json.RawMessage) error {
		if string(bytes.TrimSpace(raw)) == "null" {
			return errors.New("reviews: null entry")
		}
		var rv Review
		if err := json.Unmarshal(raw, &rv); err != nil {
			return fmt.Errorf("reviews: %w", err)
		}
		out = append(out, rv)
		return nil
	}
	for _, it := range items {
		if !bytes.HasPrefix(bytes.TrimSpace(it), []byte("[")) {
			if err := one(it); err != nil {
				return nil, err
			}
			continue
		}
		var page []json.RawMessage
		if err := json.Unmarshal(it, &page); err != nil {
			return nil, fmt.Errorf("reviews: %w", err)
		}
		for _, raw := range page {
			if err := one(raw); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

var loginRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

// asciiLower folds ASCII letters only, so that no other character can
// match a login by Unicode case folding.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// ParseAuthorizers reads one GitHub login per line. Text after a "#" and
// blank lines are ignored.
func ParseAuthorizers(r io.Reader) ([]string, error) {
	out := []string{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		f := strings.Fields(line)
		switch len(f) {
		case 0:
		case 1:
			if !loginRE.MatchString(f[0]) {
				return nil, fmt.Errorf("line %d: %q is not a GitHub login", n, f[0])
			}
			out = append(out, f[0])
		default:
			return nil, fmt.Errorf("line %d: want one login per line", n)
		}
	}
	return out, sc.Err()
}

// Authorized returns the sorted logins of the authorizers whose last
// decisive review approves headSHA. Decisive states are APPROVED,
// CHANGES_REQUESTED and DISMISSED; the latest by submission time wins and
// a later one in the input breaks a tie. Reviews that are not submitted
// are ignored. Logins compare case-insensitively and are reported as
// written in authorizers.
func Authorized(reviews []Review, headSHA string, authorizers []string) []string {
	last := map[string]Review{}
	for _, r := range reviews {
		switch r.State {
		case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
		default:
			continue
		}
		if r.SubmittedAt.IsZero() {
			continue
		}
		k := asciiLower(r.User.Login)
		if p, ok := last[k]; !ok || !r.SubmittedAt.Before(p.SubmittedAt) {
			last[k] = r
		}
	}
	out := []string{}
	for _, a := range authorizers {
		if r, ok := last[asciiLower(a)]; ok && r.State == "APPROVED" && r.CommitID == headSHA && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	slices.Sort(out)
	return out
}
