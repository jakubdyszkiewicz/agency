// Package scripts_test covers the repository's local installation scripts.
package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// boardSandbox is an isolated mise installation with a global Node that
// provides paseo and a repository that pins a different Node, laid out like
// a host where `npm i -g @getpaseo/cli` ran under the global Node.
type boardSandbox struct {
	home, repo, data, tools, log string
	paseoBin, globalNode         string
}

const (
	globalNode = "22.0.0"
	repoNode   = "24.0.0"
)

func newBoardSandbox(t *testing.T, installPaseo bool) *boardSandbox {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("install-board.sh is a bash script")
	}
	root := t.TempDir()
	s := &boardSandbox{
		home:  filepath.Join(root, "home"),
		repo:  filepath.Join(root, "home", "dev", "awf"),
		data:  filepath.Join(root, "home", ".local", "share", "mise"),
		tools: filepath.Join(root, "tools"),
		log:   filepath.Join(root, "paseo.log"),
	}
	s.paseoBin = filepath.Join(s.data, "installs", "node", globalNode, "bin")
	s.globalNode = filepath.Join(s.paseoBin, "node")

	for _, v := range []string{globalNode, repoNode} {
		writeExecutable(t, filepath.Join(s.data, "installs", "node", v, "bin", "node"), "#!/bin/sh\necho node-"+v+"\n")
	}
	if installPaseo {
		// The fake CLI records its arguments and the node its
		// `#!/usr/bin/env node` shebang would run.
		writeExecutable(t, filepath.Join(s.paseoBin, "paseo"), `#!/usr/bin/env bash
printf '%s|node=%s\n' "$*" "$(command -v node)" >>"$PASEO_TEST_LOG"
if [[ "$1 $2" == "plugin ls" ]]; then echo '[]'; fi
`)
	}
	writeFile(t, filepath.Join(s.home, ".config", "mise", "config.toml"), "[tools]\nnode = \""+globalNode+"\"\n")

	// The repository: the real script, a built board and a mise.toml that
	// pins another Node, with the task as the real mise.toml defines it.
	script, err := os.ReadFile("install-board.sh")
	if err != nil {
		t.Fatal(err)
	}
	writeExecutable(t, filepath.Join(s.repo, "scripts", "install-board.sh"), string(script))
	writeFile(t, filepath.Join(s.repo, ".dev", "board", "manifest.json"), "{}\n")
	writeFile(t, filepath.Join(s.repo, "mise.toml"), `[tools]
node = "`+repoNode+`"

[tasks.'local:board:install']
run = "./scripts/install-board.sh"
`)

	// Tools the task needs besides paseo, resolved from the caller's
	// environment before it is replaced.
	s.linkTool(t, "mise", lookPath(t, "mise"))
	s.linkTool(t, "jq", resolveJQ(t))

	s.mise(t, nil, "reshim")
	return s
}

func (s *boardSandbox) env(path string, extra []string) []string {
	return append([]string{
		"HOME=" + s.home,
		"PATH=" + path,
		"MISE_DATA_DIR=" + s.data,
		"MISE_CONFIG_DIR=" + filepath.Join(s.home, ".config", "mise"),
		"MISE_CACHE_DIR=" + filepath.Join(s.home, ".cache", "mise"),
		"MISE_STATE_DIR=" + filepath.Join(s.home, ".local", "state", "mise"),
		"MISE_TRUSTED_CONFIG_PATHS=" + s.repo,
		"MISE_AUTO_INSTALL=false",
		"MISE_NOT_FOUND_AUTO_INSTALL=false",
		"MISE_EXEC_AUTO_INSTALL=false",
		"MISE_TASK_RUN_AUTO_INSTALL=false",
		"XDG_DATA_HOME=" + filepath.Join(s.home, ".local", "share"),
		"PASEO_TEST_LOG=" + s.log,
	}, extra...)
}

func (s *boardSandbox) basePath() string { return s.tools + ":/usr/bin:/bin" }

// shimPath is PATH in a shell where mise is activated with shims.
func (s *boardSandbox) shimPath() string {
	return filepath.Join(s.data, "shims") + ":" + s.basePath()
}

func (s *boardSandbox) mise(t *testing.T, extra []string, args ...string) {
	t.Helper()
	cmd := exec.Command(filepath.Join(s.tools, "mise"), args...)
	cmd.Dir = s.repo
	cmd.Env = s.env(s.basePath(), extra)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mise %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// install runs `mise run local:board:install` from the repository root.
func (s *boardSandbox) install(path string, extra ...string) (string, error) {
	cmd := exec.Command(filepath.Join(s.tools, "mise"), "run", "local:board:install")
	cmd.Dir = s.repo
	cmd.Env = s.env(path, extra)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (s *boardSandbox) calls(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(s.log)
	if err != nil {
		t.Fatalf("paseo was never run: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func (s *boardSandbox) assertInstalled(t *testing.T) {
	t.Helper()
	board := filepath.Join(s.home, ".local", "share", "awf", "board")
	if _, err := os.Stat(filepath.Join(board, "manifest.json")); err != nil {
		t.Fatalf("board not copied to %s: %v", board, err)
	}
	want := []string{
		"plugin ls --json|node=" + s.globalNode,
		"plugin install " + board + "|node=" + s.globalNode,
		"plugin reload awf-board|node=" + s.globalNode,
	}
	got := s.calls(t)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("paseo calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func (s *boardSandbox) linkTool(t *testing.T, name, target string) {
	t.Helper()
	if err := os.MkdirAll(s.tools, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(s.tools, name)); err != nil {
		t.Fatal(err)
	}
}

// TestInstallBoardFindsPaseoOfGlobalNode reproduces a host where paseo was
// installed under mise's global Node while the repository pins another Node.
// The task must use the paseo the user runs outside the repository, with the
// Node it was installed under.
func TestInstallBoardFindsPaseoOfGlobalNode(t *testing.T) {
	t.Run("with mise shims on PATH", func(t *testing.T) {
		s := newBoardSandbox(t, true)
		out, err := s.install(s.shimPath())
		if err != nil {
			t.Fatalf("local:board:install: %v\n%s", err, out)
		}
		s.assertInstalled(t)
	})
	t.Run("without mise shims on PATH", func(t *testing.T) {
		s := newBoardSandbox(t, true)
		out, err := s.install(s.basePath())
		if err != nil {
			t.Fatalf("local:board:install: %v\n%s", err, out)
		}
		s.assertInstalled(t)
	})
}

func TestInstallBoardUsesPaseoBinDir(t *testing.T) {
	s := newBoardSandbox(t, true)
	// Hide the global Node so only the override can find paseo.
	writeFile(t, filepath.Join(s.home, ".config", "mise", "config.toml"), "")
	out, err := s.install(s.basePath(), "PASEO_BIN_DIR="+s.paseoBin)
	if err != nil {
		t.Fatalf("local:board:install: %v\n%s", err, out)
	}
	s.assertInstalled(t)
}

func TestInstallBoardExplainsMissingPaseo(t *testing.T) {
	for name, path := range map[string]func(*boardSandbox) string{
		"with mise shims on PATH":    (*boardSandbox).shimPath,
		"without mise shims on PATH": (*boardSandbox).basePath,
	} {
		t.Run(name, func(t *testing.T) {
			s := newBoardSandbox(t, false)
			out, err := s.install(path(s))
			if err == nil {
				t.Fatalf("local:board:install succeeded without paseo:\n%s", out)
			}
			if !strings.Contains(out, "PASEO_BIN_DIR") {
				t.Fatalf("failure does not mention PASEO_BIN_DIR:\n%s", out)
			}
		})
	}
}

func lookPath(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Fatalf("%s is required: %v", name, err)
	}
	return path
}

// resolveJQ finds a jq binary that runs without the caller's mise data, so
// not a mise shim.
func resolveJQ(t *testing.T) string {
	t.Helper()
	if out, err := exec.Command("mise", "which", "jq").Output(); err == nil {
		return strings.TrimSpace(string(out))
	}
	return lookPath(t, "jq")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	writeFile(t, path, content)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}
