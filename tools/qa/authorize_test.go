package main

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

const headSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func rev(login, state, commit string, minute int) Review {
	var r Review
	r.User.Login = login
	r.State = state
	r.CommitID = commit
	r.SubmittedAt = time.Date(2026, 12, 1, 10, minute, 0, 0, time.UTC)
	return r
}

func TestAuthorized(t *testing.T) {
	old := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	zero := rev("jobrunner", "APPROVED", headSHA, 0)
	zero.SubmittedAt = time.Time{}
	for _, tc := range []struct {
		name    string
		reviews []Review
		auth    []string
		want    []string
	}{
		{"approved_on_head", []Review{rev("jobrunner", "APPROVED", headSHA, 1)}, []string{"jobrunner"}, []string{"jobrunner"}},
		{"approval_on_older_commit", []Review{rev("jobrunner", "APPROVED", old, 1)}, []string{"jobrunner"}, []string{}},
		{"approved_then_dismissed", []Review{rev("jobrunner", "APPROVED", headSHA, 1), rev("jobrunner", "DISMISSED", headSHA, 2)}, []string{"jobrunner"}, []string{}},
		{"approved_then_commented", []Review{rev("jobrunner", "APPROVED", headSHA, 1), rev("jobrunner", "COMMENTED", headSHA, 2)}, []string{"jobrunner"}, []string{"jobrunner"}},
		{"not_an_authorizer", []Review{rev("agent-mihi[bot]", "APPROVED", headSHA, 1)}, []string{"jobrunner"}, []string{}},
		{"changes_requested_after_approval", []Review{rev("jobrunner", "APPROVED", headSHA, 1), rev("jobrunner", "CHANGES_REQUESTED", headSHA, 2)}, []string{"jobrunner"}, []string{}},
		{"no_reviews", nil, []string{"jobrunner"}, []string{}},
		{"no_authorizers", []Review{rev("jobrunner", "APPROVED", headSHA, 1)}, nil, []string{}},
		{"case_insensitive_reports_as_written", []Review{rev("JobRunner", "APPROVED", headSHA, 1)}, []string{"jobrunner"}, []string{"jobrunner"}},
		{"out_of_order_input", []Review{rev("jobrunner", "DISMISSED", headSHA, 2), rev("jobrunner", "APPROVED", headSHA, 1)}, []string{"jobrunner"}, []string{}},
		{"pending_ignored", []Review{rev("jobrunner", "APPROVED", headSHA, 1), zero, rev("jobrunner", "PENDING", headSHA, 5)}, []string{"jobrunner"}, []string{"jobrunner"}},
		{"unsubmitted_approval_ignored", []Review{zero}, []string{"jobrunner"}, []string{}},
		{"tie_later_wins", []Review{rev("jobrunner", "APPROVED", headSHA, 1), rev("jobrunner", "CHANGES_REQUESTED", headSHA, 1)}, []string{"jobrunner"}, []string{}},
		{"sorted", []Review{rev("zed", "APPROVED", headSHA, 1), rev("amy", "APPROVED", headSHA, 1)}, []string{"zed", "amy"}, []string{"amy", "zed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Authorized(tc.reviews, headSHA, tc.auth)
			if got == nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestParseReviews(t *testing.T) {
	one := `{"id":1,"user":{"login":"a","id":3},"state":"APPROVED","commit_id":"c1","submitted_at":"2026-12-01T10:00:00Z"}`
	two := `{"user":{"login":"b"},"state":"COMMENTED","commit_id":"c2","submitted_at":"2026-12-01T11:00:00Z"}`
	for _, tc := range []struct {
		name, in string
		want     int
		wantErr  bool
	}{
		{"slurped_pages", "[[" + one + "],[" + two + "]]", 2, false},
		{"flat", "[" + one + "," + two + "]", 2, false},
		{"empty_array", "[]", 0, false},
		{"invalid", "{not json", 0, true},
		{"empty_input", "", 0, true},
		{"object", one, 0, true},
		{"unslurped_pages", "[" + one + "][" + two + "]", 0, true},
		{"trailing_garbage", "[] x", 0, true},
		{"null_page", "[[" + one + "],null]", 0, true},
		{"null_item", "[null]", 0, true},
		{"null_in_page", "[[null]]", 0, true},
		{"bad_time", `[{"submitted_at":"yesterday"}]`, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseReviews(strings.NewReader(tc.in))
			if (err != nil) != tc.wantErr || len(got) != tc.want {
				t.Fatalf("got %d reviews, err %v", len(got), err)
			}
		})
	}
	got, _ := ParseReviews(strings.NewReader("[[" + one + "]]"))
	if got[0].User.Login != "a" || got[0].State != "APPROVED" || got[0].CommitID != "c1" || got[0].SubmittedAt.IsZero() {
		t.Errorf("%+v", got[0])
	}
}

func TestParseAuthorizers(t *testing.T) {
	got, err := ParseAuthorizers(strings.NewReader("# header\n\njobrunner  # me\n  Other \n"))
	if err != nil || !reflect.DeepEqual(got, []string{"jobrunner", "Other"}) {
		t.Errorf("%v %v", got, err)
	}
	got, err = ParseAuthorizers(strings.NewReader("# only comments\n"))
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("%#v %v", got, err)
	}
	if _, err = ParseAuthorizers(strings.NewReader("two words\n")); err == nil {
		t.Error("want error for two fields")
	}
}

func TestRepoAuthorizersFile(t *testing.T) {
	f, err := os.Open("../../.github/policy/authorizers.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	got, err := ParseAuthorizers(f)
	if err != nil || !reflect.DeepEqual(got, []string{"jobrunner"}) {
		t.Errorf("%v %v", got, err)
	}
}

func TestSlurpedLaterPageRevokes(t *testing.T) {
	in := `[[{"user":{"login":"jobrunner"},"state":"APPROVED","commit_id":"` + headSHA + `","submitted_at":"2026-12-01T10:00:00Z"}],
[{"user":{"login":"jobrunner"},"state":"CHANGES_REQUESTED","commit_id":"` + headSHA + `","submitted_at":"2026-12-01T11:00:00Z"}]]`
	rs, err := ParseReviews(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if got := Authorized(rs, headSHA, []string{"jobrunner"}); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestParseAuthorizersInvalidLogin(t *testing.T) {
	for _, l := range []string{"@jobrunner", "jobrunner[bot]", "-x", strings.Repeat("a", 40), "jö"} {
		if _, err := ParseAuthorizers(strings.NewReader(l + "\n")); err == nil {
			t.Errorf("%q accepted", l)
		}
	}
}

func TestAuthorizedNonASCIILoginNeverMatches(t *testing.T) {
	// U+212A KELVIN SIGN folds to "k" under Unicode case folding.
	got := Authorized([]Review{rev("\u212Aate", "APPROVED", headSHA, 1)}, headSHA, []string{"kate"})
	if len(got) != 0 {
		t.Errorf("got %v", got)
	}
}
