package slt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const root = "../.."

// The files are written by a tool, so what is in them has to be what it writes.
func TestFiles_AreAsTheToolWritesThem(t *testing.T) {
	files, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	texts, err := Texts(files)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range texts {
		got, err := os.ReadFile(filepath.Join(root, Dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Errorf("%s is not as `go run ./test/slt/extract` writes it", name)
		}
	}
	for _, f := range files {
		if len(f.Cases) == 0 {
			t.Errorf("%s has no cases", f.Source)
		}
		for _, c := range f.Cases {
			if c.Stage < 1 || c.Stage > 5 || c.Line < 1 || c.SQL == "" || c.Ordered && c.Fails {
				t.Errorf("%s: line %d is no case: %+v", f.Source, c.Line, c)
			}
		}
	}
}

func TestFiles_KeepTheLicense(t *testing.T) {
	text, err := os.ReadFile(filepath.Join(root, Dir, "LICENSE"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Copyright", "DuckDB", "Permission is hereby granted, free of charge"} {
		if !strings.Contains(string(text), want) {
			t.Errorf("LICENSE does not contain %q", want)
		}
	}
}

func TestLoad_RejectsWhatIsNoCase(t *testing.T) {
	cases := []struct{ name, text, want string }{
		{"an input that is not there", `[{"source":"test/sql/a/b.test","inputs":[[]],"cases":[{"line":1,"stage":1,"input":1,"sql":"FROM stdin"}]}]`, "input 1 of 1"},
		{"a key that is not known", `[{"source":"test/sql/a/b.test","inputs":[[]],"expected":[]}]`, "expected"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, Dir), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, Dir, "a.json"), []byte(c.text), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Load = %v, want an error with %q", err, c.want)
			}
		})
	}
	if _, err := Load(t.TempDir()); err == nil {
		t.Error("Load of a directory without cases gave no error")
	}
}
