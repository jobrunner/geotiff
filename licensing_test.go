package geotiff

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// derivedFiles lists the source files that are translated from, or closely
// follow, code of other projects, with the license text each one must point
// to in its header comment. NOTICE describes the same files. Add new derived
// code here, to NOTICE and to LICENSES, as CONTRIBUTING.md explains.
var derivedFiles = map[string][]string{
	"lerc/*.go":                {"lerc/NOTICE"},
	"internal/ccitt/ccitt.go":  {"LICENSES/libtiff.txt"},
	"internal/ccitt/tables.go": {"LICENSES/libtiff.txt"},
	"block.go":                 {"LICENSES/libtiff.txt"},
	"crs/sterea.go":            {"LICENSES/PROJ.txt"},
	"crs/somerc.go":            {"LICENSES/PROJ.txt"},
	"codec/upsample.go":        {"LICENSES/IJG-README.txt", "LICENSES/libwebp.txt"},
	"datatype.go":              {"LICENSES/GDAL.txt"},
}

// licenseRef matches references to third-party license files in comments.
// A trailing sentence period is not part of the name.
var licenseRef = regexp.MustCompile(`LICENSES/[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*|lerc/NOTICE`)

// fileHeader returns the comments of a Go file before its package clause.
func fileHeader(t *testing.T, path string) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments|parser.PackageClauseOnly)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, cg := range f.Comments {
		if cg.Pos() < f.Package {
			b.WriteString(cg.Text())
		}
	}
	return b.String()
}

// sourceFiles returns all non-test Go files of the module outside testdata.
func sourceFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(".", func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") && p != ".") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			files = append(files, filepath.ToSlash(p))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestProjectLicense checks that the project is licensed under Apache 2.0.
func TestProjectLicense(t *testing.T) {
	b, err := os.ReadFile("LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "Apache License") || !strings.Contains(string(b), "Version 2.0, January 2004") {
		t.Fatal("LICENSE is not the Apache License 2.0")
	}
}

// TestDerivedFilesHaveHeaders checks that every derived file names the
// license it is used under, and that the license text exists.
func TestDerivedFilesHaveHeaders(t *testing.T) {
	for pattern, licenses := range derivedFiles {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Errorf("%s: no files (pattern %v)", pattern, err)
			continue
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			header := fileHeader(t, f)
			for _, lic := range licenses {
				if !strings.Contains(header, lic) {
					t.Errorf("%s: header does not reference %s", f, lic)
				}
				if _, err := os.Stat(lic); err != nil {
					t.Errorf("%s: license file %s missing", f, lic)
				}
			}
		}
	}
}

// TestNoUnregisteredDerivedFiles fails when a source file points to a
// third-party license but is not registered in derivedFiles (and therefore
// probably not in NOTICE either).
func TestNoUnregisteredDerivedFiles(t *testing.T) {
	registered := map[string]bool{}
	for pattern := range derivedFiles {
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			registered[filepath.ToSlash(f)] = true
		}
	}
	for _, f := range sourceFiles(t) {
		if refs := licenseRef.FindAllString(fileHeader(t, f), -1); len(refs) > 0 && !registered[f] {
			t.Errorf("%s references %v but is not listed in derivedFiles", f, refs)
		}
	}
}

// TestNoticeMatchesLicenses checks that NOTICE mentions every derived file
// or its directory, and every license text in LICENSES, and that the files
// it refers to exist.
func TestNoticeMatchesLicenses(t *testing.T) {
	b, err := os.ReadFile("NOTICE")
	if err != nil {
		t.Fatal(err)
	}
	notice := string(b)
	var patterns []string
	for p := range derivedFiles {
		patterns = append(patterns, p)
	}
	sort.Strings(patterns)
	for _, p := range patterns {
		name := strings.TrimSuffix(p, "*.go")
		dir := filepath.ToSlash(filepath.Dir(p)) + "/"
		if !strings.Contains(notice, name) && (dir == "./" || !strings.Contains(notice, dir)) {
			t.Errorf("NOTICE does not mention %s", name)
		}
	}
	texts, _ := filepath.Glob("LICENSES/*")
	for _, f := range texts {
		if !strings.Contains(notice, filepath.ToSlash(f)) {
			t.Errorf("NOTICE does not mention %s", f)
		}
	}
	for _, ref := range licenseRef.FindAllString(notice, -1) {
		if _, err := os.Stat(ref); err != nil {
			t.Errorf("NOTICE refers to missing %s", ref)
		}
	}
}
