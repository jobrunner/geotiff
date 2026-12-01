package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBaselineRoundTrip(t *testing.T) {
	header, entries, err := readBaseline("testdata/baseline.txt")
	if err != nil {
		t.Fatal(err)
	}
	if want := "# Coverage floors.\n# Second comment line.\n"; header != want {
		t.Errorf("header %q, want %q", header, want)
	}
	if len(entries) != 2 || entries[0].Pkg != "." || entries[0].Values[0] != 66.6 || entries[1].Pkg != "codec" || entries[1].Values[0] != 80 {
		t.Fatalf("entries %+v", entries)
	}
	out := filepath.Join(t.TempDir(), "b.txt")
	if err := writeBaseline(out, header, entries); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	want, _ := os.ReadFile("testdata/baseline.txt")
	if string(got) != string(want) {
		t.Errorf("written baseline\n%s\nwant\n%s", got, want)
	}
}

func TestBaselineErrors(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"value":     ". abc\n",
		"columns":   ".\n",
		"duplicate": ". 1\n. 2\n",
	} {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(content), 0o644)
		if _, _, err := readBaseline(p); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestBaselineRejectsInvalidValues(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"NaN", "Inf", "-0.1", "100.1"} {
		p := filepath.Join(dir, "b.txt")
		os.WriteFile(p, []byte(". "+v+"\n"), 0o644)
		if _, _, err := readBaseline(p); err == nil {
			t.Errorf("value %s: no error", v)
		}
	}
}
