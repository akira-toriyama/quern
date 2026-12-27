package oracle

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The root is the one of the repository that the program was built from, from
// any working directory: one outside the repository, one in another module, and
// one below the root. go test starts in the directory of the package.
func TestFindRoot_FromAnyDirectory(t *testing.T) {
	if _, file, _, _ := runtime.Caller(0); !filepath.IsAbs(file) {
		t.Skip("the build has no paths of its source (-trimpath), so only the working directory says where the root is")
	}
	want, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "go.mod"), []byte("module example.com/other\n\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, dir string }{
		{"outside the repository", t.TempDir()},
		{"in another module", other},
		{"below the root", filepath.Join(want, "test", "gen")},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Chdir(c.dir)
			got, err := findRoot()
			if err != nil || got != want {
				t.Errorf("findRoot() in %s = %q, %v; want %q", c.dir, got, err, want)
			}
		})
	}
}
