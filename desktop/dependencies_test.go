package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestDesktopProcessDependencies(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows"} {
		for _, arch := range []string{"arm64", "amd64"} {
			t.Run(platform+"/"+arch, func(t *testing.T) {
				cmd := exec.CommandContext(t.Context(), "go", "list", "-f", `{{.ImportPath}} {{join .Deps " "}}`, ".", "./cmd/flitkind", "./cmd/flitkinctl")
				cmd.Env = append(os.Environ(), "GOOS="+platform, "GOARCH="+arch, "CGO_ENABLED=0")
				cmd.Stderr = os.Stderr
				out, err := cmd.Output()
				if err != nil {
					t.Fatal(err)
				}
				want := map[string]bool{"flitkin": true, "flitkin/cmd/flitkind": true, "flitkin/cmd/flitkinctl": true}
				for line := range strings.Lines(string(out)) {
					packages := strings.Fields(line)
					if len(packages) < 2 || !want[packages[0]] {
						t.Fatalf("unexpected go list output %q", line)
					}
					delete(want, packages[0])
					for _, dep := range packages[1:] {
						switch dep {
						case "flitkin/internal/core", "flitkin/internal/stream", "flitkin/internal/share", "flitkin/internal/clipsync":
							if packages[0] != "flitkin/cmd/flitkind" {
								t.Errorf("%s imports daemon dependency %s", packages[0], dep)
							}
						}
						if packages[0] != "flitkin" && (dep == "flitkin/internal/gui" || strings.HasPrefix(dep, "github.com/egoist/mygo")) {
							t.Errorf("%s imports window dependency %s", packages[0], dep)
						}
					}
				}
				if len(want) != 0 {
					t.Fatalf("missing entry points: %v", want)
				}
			})
		}
	}
}
