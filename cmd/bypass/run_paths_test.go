package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveRunCommandRejectsSymlinkedScripts(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "real.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.sh")
	if err := os.Symlink(script, link); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
	}{
		{"shell flag", []string{"bash", "-e", link}},
		{"shell option value", []string{"bash", "-o", "pipefail", link}},
		{"shell after terminator", []string{"bash", "--", link}},
		{"shell combined flags", []string{"bash", "-eu", link}},
		{"python flag", []string{"python3", "-u", link}},
		{"python separate option value", []string{"python3", "-W", "ignore", "-u", link}},
		{"node flag", []string{"node", "--no-warnings", link}},
		{"node separate option value", []string{"node", "--require", "./preload.js", link}},
		{"ruby", []string{"ruby", "-I", "lib", link}},
		{"perl", []string{"perl", "-I", "lib", link}},
		{"php", []string{"php", "-d", "memory_limit=1G", link}},
		{"php file option", []string{"php", "-f", link}},
		{"pwsh file option", []string{"pwsh", "-NoProfile", "-File", link}},
		{"pwsh execution policy", []string{"pwsh", "-ExecutionPolicy", "Bypass", "-File", link}},
		{"lua", []string{"lua", "-l", "mod", link}},
		{"deno run", []string{"deno", "run", "--allow-read", link}},
		{"bun run", []string{"bun", "run", link}},
		{"env wrapper", []string{"env", "bash", "-e", link}},
		{"env options", []string{"env", "-u", "HOME", "python3", "-W", "ignore", link}},
		{"nohup wrapper", []string{"nohup", "bash", "-e", link}},
		{"timeout wrapper", []string{"timeout", "10", "bash", "-e", link}},
		{"timeout options", []string{"timeout", "-s", "KILL", "10", "python3", "-u", link}},
		{"nice wrapper", []string{"nice", "-n", "5", "bash", "-e", link}},
		{"stdbuf wrapper", []string{"stdbuf", "-oL", "bash", "-e", link}},
		{"setsid wrapper", []string{"setsid", "bash", "-e", link}},
		{"sudo wrapper", []string{"sudo", "-u", "root", "bash", "-e", link}},
		{"doas wrapper", []string{"doas", "-u", "root", "bash", "-e", link}},
		{"nested wrappers", []string{"timeout", "10", "env", "bash", "-e", link}},
		{"relative symlink", []string{"bash", "-e", "link.sh"}},
		{"env split string", []string{"env", "-S", "bash -e '" + link + "'"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resolveRunCommand(tc.args, root)
			if err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Fatalf("resolveRunCommand(%q) error = %v, want symlink rejection", tc.args, err)
			}
		})
	}
}

func TestResolveRunCommandRejectsSymlinkedParentAndEnvDirectory(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realDir := filepath.Join(root, "real")
	if err := os.Mkdir(realDir, 0700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(realDir, "script.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(root, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	linkScript := filepath.Join(root, "link-script.sh")
	if err := os.Symlink(script, linkScript); err != nil {
		t.Fatal(err)
	}
	for name, command := range map[string][]string{
		"parent symlink": {"bash", "-e", "link/script.sh"},
		"env chdir":      {"env", "-C", "link", "bash", "script.sh"},
		"script link":    {"bash", "-e", "link-script.sh"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := resolveRunCommand(command, root); err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Fatalf("error = %v, want symlink rejection", err)
			}
		})
	}
}

func TestResolveRunCommandNormalizesScriptPaths(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "script.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "work"), 0700); err != nil {
		t.Fatal(err)
	}
	workScript := filepath.Join(root, "work", "script.sh")
	if err := os.WriteFile(workScript, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
		want int
	}{
		{"shell flags", []string{"bash", "-e", "script.sh"}, 2},
		{"shell option value", []string{"bash", "-o", "pipefail", "script.sh"}, 3},
		{"env wrapper", []string{"env", "-u", "HOME", "bash", "-e", "script.sh"}, 5},
		{"env chdir", []string{"env", "-C", "work", "bash", "-e", "script.sh"}, 5},
		{"timeout wrapper", []string{"timeout", "-s", "KILL", "10", "bash", "script.sh"}, 5},
		{"php file option", []string{"php", "-f", "script.sh"}, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resolved, err := resolveRunCommand(tc.args, root)
			if err != nil {
				t.Fatal(err)
			}
			want := script
			if tc.name == "env chdir" {
				want = workScript
			}
			if resolved[tc.want] != want {
				t.Fatalf("resolved[%d] = %q, want %q (command %q)", tc.want, resolved[tc.want], want, resolved)
			}
		})
	}
}

func TestResolveRunCommandAllowsNonScriptPaths(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "real.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.sh")
	if err := os.Symlink(script, link); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
	}{
		{"shell command string", []string{"bash", "-c", "true", link}},
		{"shell stdin", []string{"bash", "-s", link}},
		{"python module", []string{"python3", "-m", "http.server", link}},
		{"python command", []string{"python3", "-c", "pass", link}},
		{"node eval", []string{"node", "-e", "console.log(1)", link}},
		{"deno eval", []string{"deno", "eval", "console.log(1)", link}},
		{"bun package script", []string{"bun", "run", "dev", link}},
		{"script argument", []string{"bash", "-e", script, link}},
		{"wrapped script argument", []string{"timeout", "5", "bash", "-e", script, link}},
		{"env split package script", []string{"env", "bash", "-c", "true", link}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := resolveRunCommand(tc.args, root); err != nil {
				t.Fatalf("resolveRunCommand(%q) = %v", tc.args, err)
			}
		})
	}
}

func TestSplitShellWords(t *testing.T) {
	got, err := splitShellWords(`bash -e "script with spaces.sh" 'single arg' escaped\ arg`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bash", "-e", "script with spaces.sh", "single arg", "escaped arg"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("splitShellWords = %q, want %q", got, want)
	}
	if _, err := splitShellWords(`bash "unterminated`); err == nil {
		t.Fatal("accepted unterminated quote")
	}
}

func TestRunCLIRejectsSymlinkedScriptsBehindFlagsAndWrappers(t *testing.T) {
	if os.Getenv("BYPASS_SCRIPT_PATH_HELPER") == "1" {
		if err := run(os.Args[3:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shellScript := filepath.Join(root, "real.sh")
	if err := os.WriteFile(shellScript, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	shellLink := filepath.Join(root, "link.sh")
	if err := os.Symlink(shellScript, shellLink); err != nil {
		t.Fatal(err)
	}
	pythonScript := filepath.Join(root, "real.py")
	if err := os.WriteFile(pythonScript, []byte("print('ran')\n"), 0700); err != nil {
		t.Fatal(err)
	}
	pythonLink := filepath.Join(root, "link.py")
	if err := os.Symlink(pythonScript, pythonLink); err != nil {
		t.Fatal(err)
	}

	physical := func(name string) string {
		path, err := exec.LookPath(name)
		if err != nil {
			return ""
		}
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return ""
		}
		return path
	}
	bash := physical("bash")
	python := physical("python3")
	env := physical("env")
	timeout := physical("timeout")
	var tests []struct {
		name    string
		command []string
	}
	if bash != "" {
		tests = append(tests,
			struct {
				name    string
				command []string
			}{"bash flag", []string{bash, "-e", shellLink}},
		)
		if env != "" {
			tests = append(tests,
				struct {
					name    string
					command []string
				}{"env wrapper", []string{env, "bash", "-e", shellLink}},
			)
		}
		if timeout != "" {
			tests = append(tests,
				struct {
					name    string
					command []string
				}{"timeout wrapper", []string{timeout, "5", "bash", "-e", shellLink}},
			)
		}
	}
	if python != "" {
		tests = append(tests,
			struct {
				name    string
				command []string
			}{"python flag", []string{python, "-u", pythonLink}},
		)
	}
	if len(tests) == 0 {
		t.Skip("no supported interpreter available")
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"-test.run=^TestRunCLIRejectsSymlinkedScriptsBehindFlagsAndWrappers$", "--", "run", "--"}, tc.command...)
			cmd := exec.Command(os.Args[0], args...)
			cmd.Env = []string{"BYPASS_SCRIPT_PATH_HELPER=1", "HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
			var output bytes.Buffer
			cmd.Stdout = &output
			cmd.Stderr = &output
			err := cmd.Run()
			if err == nil {
				t.Fatalf("command %q was accepted; output: %s", tc.command, output.String())
			}
			if !strings.Contains(output.String(), "symlink paths are unsupported") {
				t.Fatalf("error did not report symlink: %v; output: %s", err, output.String())
			}
		})
	}
}
