package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	runpkg "bypass/internal/run"
)

type optionKind uint8

const (
	optFlag optionKind = iota
	optValue
	optModulePath
	optScript
	optStopValue
	optStopFlag
	optOptionalAttached
)

type interpreterSpec struct {
	short          map[byte]optionKind
	long           map[string]optionKind
	chdirShort     map[byte]bool
	chdirLong      map[string]bool
	plusOptions    bool
	singleDashLong bool
	optionalScript bool
	subcommands    map[string]subcommandKind
}

type subcommandKind uint8

const (
	subcommandStop subcommandKind = iota
	subcommandRun
	subcommandPackageRun
)

func optionKinds(flags, values, scripts, stopValues, stopFlags string, long map[string]optionKind) (map[byte]optionKind, map[string]optionKind) {
	short := make(map[byte]optionKind)
	for i := 0; i < len(flags); i++ {
		short[flags[i]] = optFlag
	}
	for i := 0; i < len(values); i++ {
		short[values[i]] = optValue
	}
	for i := 0; i < len(scripts); i++ {
		short[scripts[i]] = optScript
	}
	for i := 0; i < len(stopValues); i++ {
		short[stopValues[i]] = optStopValue
	}
	for i := 0; i < len(stopFlags); i++ {
		short[stopFlags[i]] = optStopFlag
	}
	if long == nil {
		long = make(map[string]optionKind)
	}
	return short, long
}

func longOptions(flags, values, scripts, stopValues, stopFlags []string) map[string]optionKind {
	long := make(map[string]optionKind)
	for _, name := range flags {
		long[name] = optFlag
	}
	for _, name := range values {
		long[name] = optValue
	}
	for _, name := range scripts {
		long[name] = optScript
	}
	for _, name := range stopValues {
		long[name] = optStopValue
	}
	for _, name := range stopFlags {
		long[name] = optStopFlag
	}
	return long
}

func interpreterSpecFor(rawName string) (interpreterSpec, bool) {
	name := strings.ToLower(strings.TrimSuffix(rawName, ".exe"))
	shellShort, shellLong := optionKinds(
		"abefhkmnptuvxBCEHPT",
		"oO",
		"",
		"c",
		"sS",
		longOptions(
			[]string{"login", "noprofile", "norc", "posix", "restricted", "verbose", "debugger", "noediting", "protected", "dump-strings", "dump-po-strings"},
			[]string{"rcfile", "init-file"},
			nil,
			[]string{"command"},
			[]string{"help", "version"},
		),
	)
	shell := interpreterSpec{short: shellShort, long: shellLong, plusOptions: true}

	if name == "fish" {
		fishShort, fishLong := optionKinds(
			"ilnPvh",
			"",
			"",
			"c",
			"",
			longOptions(
				[]string{"interactive", "login", "no-config", "private", "profile", "help", "version"},
				[]string{"init-command"},
				nil,
				[]string{"command"},
				nil,
			),
		)
		fishShort['C'] = optValue
		fishLong["init-command"] = optValue
		return interpreterSpec{short: fishShort, long: fishLong, plusOptions: false}, true
	}

	switch {
	case name == "sh", name == "bash", name == "zsh", name == "dash", name == "ksh", name == "mksh", name == "ash", hasVersionSuffix(name, "ksh"):
		return shell, true
	case hasVersionSuffix(name, "python"):
		short, long := optionKinds(
			"bBdEiIOPqRsSuvVWx",
			"",
			"",
			"cm",
			"h?",
			longOptions(
				[]string{},
				[]string{"check-hash-based-pycs"},
				nil,
				[]string{},
				[]string{"help", "help-env", "help-xoptions", "help-all", "version"},
			),
		)
		short['W'], short['X'], short['Q'] = optValue, optValue, optValue
		return interpreterSpec{short: short, long: long}, true
	case hasVersionSuffix(name, "node"):
		short, long := optionKinds(
			"",
			"C",
			"",
			"ep",
			"",
			longOptions(
				nil,
				[]string{
					"allow-fs-read", "allow-fs-write", "bench-isolation", "bench-name-pattern", "bench-reporter",
					"bench-reporter-destination", "bench-samples", "bench-warmup", "build-sea", "build-snapshot-config",
					"conditions", "config-file", "cpu-prof-dir", "cpu-prof-interval", "cpu-prof-name", "debug-port",
					"diagnostic-dir", "disable-proto", "disable-warning", "dns-result-order", "env-file",
					"env-file-if-exists", "experimental-config-file", "experimental-default-config-file",
					"experimental-default-type", "experimental-loader", "experimental-package-map",
					"experimental-policy", "experimental-sea-config",
					"experimental-test-isolation", "experimental-test-tag-filter", "heap-prof-dir", "heap-prof-interval",
					"heap-prof-name", "heapsnapshot-near-heap-limit", "heapsnapshot-signal", "icu-data-dir", "import",
					"input-type", "inspect-port", "inspect-publish-uid", "loader", "localstorage-file", "max-http-header-size",
					"max-old-space-size-percentage", "network-family-autoselection-attempt-timeout", "openssl-config",
					"process-timeout", "redirect-warnings", "report-dir", "report-directory", "report-filename",
					"report-signal", "require", "secure-heap", "secure-heap-min", "snapshot-blob", "test-concurrency",
					"test-coverage-branches", "test-coverage-exclude", "test-coverage-functions", "test-coverage-include",
					"test-coverage-lines", "test-global-setup", "test-isolation", "test-name-pattern", "test-random-seed",
					"test-reporter", "test-reporter-destination", "test-rerun-failures", "test-shard", "test-skip-pattern",
					"test-timeout", "title", "tls-cipher-list", "tls-keylog", "trace-event-categories",
					"trace-event-file-pattern", "trace-require-module", "unhandled-rejections", "use-largepages",
					"v8-pool-size", "vfs-load", "watch-kill-signal", "watch-path",
				},
				nil,
				[]string{"eval", "print", "run"},
				[]string{"help", "version"},
			),
		)
		short['r'] = optModulePath
		for _, option := range []string{"require", "import", "loader", "experimental-loader"} {
			long[option] = optModulePath
		}
		return interpreterSpec{short: short, long: long}, true
	case hasVersionSuffix(name, "ruby"):
		short, long := optionKinds(
			"abcCdDeEfFhIklMnpPsStTuvwWxXy",
			"",
			"",
			"e",
			"",
			longOptions(
				[]string{"check", "debug", "disable-gems", "enable-frozen-string-literal", "verbose", "version", "help", "copyright", "enable-frozen-string-literal-debug"},
				[]string{"require", "include", "directory", "encoding", "external-encoding", "internal-encoding", "parser", "backtrace-limit", "dump", "yjit-call-threshold", "yjit-exec-mem-size", "yjit-trace-exits-sample-rate", "memsize", "timeout"},
				nil,
				[]string{"eval"},
				nil,
			),
		)
		for _, ch := range []byte("rICEF") {
			short[ch] = optValue
		}
		for _, ch := range []byte("0iKTWx") {
			short[ch] = optOptionalAttached
		}
		return interpreterSpec{
			short: short, long: long,
			chdirShort: map[byte]bool{'C': true},
			chdirLong:  map[string]bool{"directory": true},
		}, true
	case hasVersionSuffix(name, "perl"):
		short, long := optionKinds(
			"0aCcdDfFgGilMnopPsStTuUvwWxX",
			"",
			"",
			"eE",
			"",
			longOptions(
				[]string{"help", "version"},
				[]string{},
				nil,
				[]string{},
				nil,
			),
		)
		for _, ch := range []byte("ImMFD") {
			if ch == 'D' {
				continue
			}
			short[ch] = optValue
		}
		return interpreterSpec{short: short, long: long}, true
	case hasVersionSuffix(name, "php"):
		short, long := optionKinds(
			"aefhilmnsvw?",
			"cdz",
			"flwF",
			"rRBE",
			"himv?",
			longOptions(
				[]string{"syntax-check", "strip", "syntax-highlight", "interactive", "info", "modules"},
				[]string{"define", "php-ini", "zend-extension", "docroot"},
				[]string{"file", "run-file", "lint"},
				[]string{"run", "server"},
				[]string{"help", "version", "ini", "rf", "rc", "re", "rz", "ri", "ry", "r", "m", "h"},
			),
		)
		short['S'] = optStopValue
		short['f'], short['l'], short['w'], short['F'] = optScript, optScript, optScript, optScript
		return interpreterSpec{short: short, long: long}, true
	case name == "deno":
		short, long := optionKinds(
			"Arq",
			"cL",
			"",
			"",
			"h",
			longOptions(
				[]string{"allow-all", "all", "check", "no-check", "quiet", "reload", "no-config", "no-lock", "unstable", "help", "version"},
				[]string{"config", "import-map", "lock", "env-file", "inspect", "inspect-brk", "inspect-wait", "cert", "location", "v8-flags", "seed", "node-modules-dir", "log-level", "ext", "watch-path", "coverage"},
				nil,
				nil,
				nil,
			),
		)
		return interpreterSpec{
			short: short, long: long,
			subcommands: map[string]subcommandKind{
				"run": subcommandRun, "serve": subcommandRun,
				"eval": subcommandStop, "test": subcommandStop, "bench": subcommandStop, "check": subcommandStop,
				"cache": subcommandStop, "fmt": subcommandStop, "lint": subcommandStop, "doc": subcommandStop,
				"info": subcommandStop, "install": subcommandStop, "uninstall": subcommandStop, "compile": subcommandStop,
				"bundle": subcommandStop, "publish": subcommandStop, "task": subcommandStop, "repl": subcommandStop,
				"lsp": subcommandStop, "coverage": subcommandStop, "init": subcommandStop, "jupyter": subcommandStop,
				"upgrade": subcommandStop, "clean": subcommandStop, "types": subcommandStop,
			},
		}, true
	case name == "bun":
		short, long := optionKinds(
			"",
			"r",
			"",
			"ep",
			"h",
			longOptions(
				[]string{"hot", "watch", "smol", "bun", "silent", "no-install", "no-cache", "watch", "cwd", "help", "version"},
				[]string{"preload", "require", "define", "loader", "env-file", "config", "cwd", "conditions", "main-fields"},
				nil,
				[]string{"eval", "print"},
				nil,
			),
		)
		return interpreterSpec{
			short: short, long: long,
			chdirLong: map[string]bool{"cwd": true},
			subcommands: map[string]subcommandKind{
				"run":   subcommandPackageRun,
				"test":  subcommandStop,
				"build": subcommandStop, "install": subcommandStop, "add": subcommandStop,
				"remove": subcommandStop, "update": subcommandStop, "upgrade": subcommandStop, "link": subcommandStop,
				"unlink": subcommandStop, "pm": subcommandStop, "x": subcommandStop, "create": subcommandStop,
				"init": subcommandStop, "repl": subcommandStop, "outdated": subcommandStop, "audit": subcommandStop,
				"publish": subcommandStop, "patch": subcommandStop, "info": subcommandStop, "completions": subcommandStop,
				"help": subcommandStop,
			},
		}, true
	case name == "lua", hasVersionSuffix(name, "lua"), name == "luajit":
		short, long := optionKinds(
			"iEWv",
			"l",
			"",
			"e",
			"",
			longOptions(
				[]string{"interactive", "version", "help"},
				[]string{},
				nil,
				[]string{},
				nil,
			),
		)
		return interpreterSpec{short: short, long: long}, true
	case name == "pwsh", name == "powershell":
		short, long := optionKinds(
			"", "", "", "", "",
			longOptions(
				[]string{"noprofile", "nologo", "noninteractive", "login", "noexit", "sta", "mta"},
				[]string{"executionpolicy", "workingdirectory", "inputformat", "outputformat", "windowstyle", "version", "configurationname", "custompipename", "settingsfile"},
				[]string{"file"},
				[]string{"command", "encodedcommand", "c", "e", "ec"},
				[]string{"help", "h", "?"},
			),
		)
		short['?'] = optStopFlag
		short['h'] = optStopFlag
		return interpreterSpec{short: short, long: long, singleDashLong: true, chdirLong: map[string]bool{"workingdirectory": true}}, true
	case name == "rscript":
		short, long := optionKinds(
			"", "", "", "e", "",
			longOptions(
				[]string{"vanilla", "slave", "quiet", "no-save", "no-restore", "no-site-file", "no-init-file"},
				[]string{"default-packages", "encoding"},
				nil,
				[]string{"expr"},
				[]string{"help", "version"},
			),
		)
		return interpreterSpec{short: short, long: long}, true
	}
	return interpreterSpec{}, false
}

func hasVersionSuffix(name, prefix string) bool {
	if name == prefix {
		return true
	}
	if !strings.HasPrefix(name, prefix) || len(name) == len(prefix) {
		return false
	}
	rest := name[len(prefix):]
	if rest[0] < '0' || rest[0] > '9' {
		return false
	}
	for i := 1; i < len(rest); i++ {
		if (rest[i] < '0' || rest[i] > '9') && rest[i] != '.' {
			return false
		}
	}
	return true
}

// resolveRunCommand validates symlink-free paths in the command that bypass run
// is about to execute. Recognized interpreter scripts are checked after parsing
// interpreter options and unwrapping common wrapper commands, then rewritten to
// their physical absolute paths.
func resolveRunCommand(command []string, base string) ([]string, error) {
	return resolveCommand(command, base, 0)
}

func resolveCommand(command []string, base string, depth int) ([]string, error) {
	if len(command) == 0 {
		return command, nil
	}
	if depth > 16 {
		return nil, errors.New("run command wrapper nesting is too deep")
	}
	if strings.ContainsRune(command[0], os.PathSeparator) {
		plain, err := plainCommandPath(base, command[0])
		if err != nil {
			return nil, err
		}
		command = append([]string(nil), command...)
		command[0] = plain
	}
	name := strings.ToLower(strings.TrimSuffix(filepath.Base(command[0]), ".exe"))
	if resolved, handled, err := resolveWrapper(name, command, base, depth); handled || err != nil {
		return resolved, err
	}
	spec, ok := interpreterSpecFor(name)
	if !ok {
		return command, nil
	}
	return resolveInterpreter(spec, command, base)
}

func plainCommandPath(base, path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("empty path")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	return runpkg.PlainPath(path)
}

// resolveNodeModulePath validates filesystem paths passed to Node's preload
// options. Bare module specifiers (for example, "ts-node/register") are left
// to Node's module resolver; relative and absolute paths are checked here.
func resolveNodeModulePath(base, value string) (string, error) {
	if strings.HasPrefix(strings.ToLower(value), "file:") {
		parsed, err := url.Parse(value)
		if err != nil || !strings.EqualFold(parsed.Scheme, "file") || (parsed.Host != "" && !strings.EqualFold(parsed.Host, "localhost")) || !filepath.IsAbs(parsed.Path) {
			return "", fmt.Errorf("cannot validate Node file URL")
		}
		plain, err := plainCommandPath(base, parsed.Path)
		if err != nil {
			return "", err
		}
		parsed.Path = plain
		parsed.RawPath = ""
		return parsed.String(), nil
	}
	if !filepath.IsAbs(value) && !strings.HasPrefix(value, "./") && !strings.HasPrefix(value, "../") && !strings.HasPrefix(value, ".\\") && !strings.HasPrefix(value, "..\\") {
		return value, nil
	}
	return plainCommandPath(base, value)
}

func setScriptArgument(args []string, index int, base string, optional bool) error {
	if index < 0 || index >= len(args) {
		return nil
	}
	if args[index] == "-" {
		return nil
	}
	path, exists, err := statCommandPath(base, args[index])
	if err != nil {
		return err
	}
	if !exists {
		if optional {
			return nil
		}
		_, err := plainCommandPath(base, args[index])
		return err
	}
	plain, err := runpkg.PlainPath(path)
	if err != nil {
		return err
	}
	args[index] = plain
	return nil
}

func statCommandPath(base, path string) (string, bool, error) {
	if path == "" {
		return "", false, fmt.Errorf("empty path")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	_, err := os.Lstat(path)
	if err == nil {
		return path, true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	return "", false, fmt.Errorf("cannot inspect path: %w", err)
}

func resolveInterpreter(spec interpreterSpec, command []string, base string) ([]string, error) {
	args := append([]string(nil), command[1:]...)
	skipSubcommand := -1
	if len(spec.subcommands) > 0 && len(args) > 0 {
		if index, kind, ok := findSubcommand(spec, args); ok {
			if kind == subcommandStop {
				return command, nil
			}
			if kind == subcommandPackageRun {
				spec.optionalScript = true
			}
			skipSubcommand = index
		}
	}
options:
	for i := 0; i < len(args); i++ {
		if i == skipSubcommand {
			continue
		}
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				if err := setScriptArgument(args, i+1, base, spec.optionalScript); err != nil {
					return nil, err
				}
			}
			break
		}
		if arg == "-" || (spec.plusOptions && arg == "+") {
			break
		}
		if strings.HasPrefix(arg, "--") || (spec.singleDashLong && strings.HasPrefix(arg, "-") && len(arg) > 1) {
			token := arg[2:]
			if !strings.HasPrefix(arg, "--") {
				token = arg[1:]
			}
			name, value, hasValue := strings.Cut(token, "=")
			if !hasValue && spec.singleDashLong {
				if colonName, colonValue, ok := strings.Cut(token, ":"); ok {
					name, value, hasValue = colonName, colonValue, true
				}
			}
			kind, ok := spec.long[strings.ToLower(name)]
			if !ok && spec.singleDashLong && len(name) == 1 {
				kind, ok = spec.short[name[0]]
			}
			if !ok {
				continue
			}
			switch kind {
			case optStopFlag, optStopValue:
				break options
			case optValue:
				if !hasValue {
					if i+1 >= len(args) {
						break options
					}
					i++
					value = args[i]
				}
				if spec.chdirLong[strings.ToLower(name)] {
					dir, err := plainCommandPath(base, value)
					if err != nil {
						return nil, err
					}
					base = dir
				}
			case optModulePath:
				if !hasValue {
					if i+1 >= len(args) {
						break options
					}
					i++
					value = args[i]
				}
				resolved, err := resolveNodeModulePath(base, value)
				if err != nil {
					return nil, err
				}
				if hasValue {
					prefix := arg[:len(arg)-len(value)]
					args[i] = prefix + resolved
				} else {
					args[i] = resolved
				}
			case optScript:
				if !hasValue {
					if i+1 >= len(args) {
						break options
					}
					if err := setScriptArgument(args, i+1, base, spec.optionalScript); err != nil {
						return nil, err
					}
					break options
				}
				path, exists, err := statCommandPath(base, value)
				if err != nil {
					return nil, err
				}
				if exists {
					plain, err := runpkg.PlainPath(path)
					if err != nil {
						return nil, err
					}
					prefix := arg[:len(arg)-len(value)]
					args[i] = prefix + plain
				} else if !spec.optionalScript {
					if _, err := plainCommandPath(base, value); err != nil {
						return nil, err
					}
				}
				break options
			case optOptionalAttached:
			}
			continue
		}
		if strings.HasPrefix(arg, "-") || (spec.plusOptions && strings.HasPrefix(arg, "+")) {
			stop, consumed, newBase, err := applyShortOptions(args, i, arg, spec, base)
			if err != nil {
				return nil, err
			}
			base = newBase
			if stop {
				break
			}
			if consumed {
				i++
			}
			continue
		}
		if err := setScriptArgument(args, i, base, spec.optionalScript); err != nil {
			return nil, err
		}
		break
	}
	return append([]string{command[0]}, args...), nil
}

// findSubcommand locates a Deno/Bun subcommand after leading global options.
// It returns the token index and kind of the first positional subcommand.
func findSubcommand(spec interpreterSpec, args []string) (int, subcommandKind, bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-" {
			return 0, 0, false
		}
		if !strings.HasPrefix(arg, "-") {
			if kind, ok := spec.subcommands[strings.ToLower(arg)]; ok {
				return i, kind, true
			}
			return 0, 0, false
		}
		if strings.HasPrefix(arg, "--") {
			name, _, hasValue := strings.Cut(arg[2:], "=")
			kind, ok := spec.long[strings.ToLower(name)]
			if !ok {
				continue
			}
			if kind == optStopFlag || kind == optStopValue {
				return 0, 0, false
			}
			if kind == optValue && !hasValue && i+1 < len(args) {
				i++
			}
			continue
		}
		cluster := arg[1:]
		for j := 0; j < len(cluster); j++ {
			kind, ok := spec.short[cluster[j]]
			if !ok || kind == optFlag {
				continue
			}
			if kind == optStopFlag || kind == optStopValue {
				return 0, 0, false
			}
			if kind == optValue && j == len(cluster)-1 && i+1 < len(args) {
				i++
			}
			break
		}
	}
	return 0, 0, false
}

func applyShortOptions(args []string, i int, token string, spec interpreterSpec, base string) (stop bool, consumedNext bool, newBase string, err error) {
	newBase = base
	cluster := token[1:]
	for j := 0; j < len(cluster); j++ {
		ch := cluster[j]
		kind, ok := spec.short[ch]
		if !ok {
			continue
		}
		switch kind {
		case optFlag:
			continue
		case optOptionalAttached:
			return false, false, newBase, nil
		case optStopFlag:
			return true, false, newBase, nil
		case optStopValue:
			return true, false, newBase, nil
		case optValue:
			rest := cluster[j+1:]
			if rest == "" {
				if i+1 >= len(args) {
					return false, false, newBase, nil
				}
				if spec.chdirShort[ch] {
					dir, err := plainCommandPath(newBase, args[i+1])
					if err != nil {
						return false, false, newBase, err
					}
					newBase = dir
				}
				return false, true, newBase, nil
			}
			if spec.chdirShort[ch] {
				dir, err := plainCommandPath(newBase, rest)
				if err != nil {
					return false, false, newBase, err
				}
				newBase = dir
			}
			return false, false, newBase, nil
		case optModulePath:
			rest := cluster[j+1:]
			if rest == "" {
				if i+1 >= len(args) {
					return false, false, newBase, nil
				}
				resolved, err := resolveNodeModulePath(base, args[i+1])
				if err != nil {
					return false, false, newBase, err
				}
				args[i+1] = resolved
				return false, true, newBase, nil
			}
			resolved, err := resolveNodeModulePath(base, rest)
			if err != nil {
				return false, false, newBase, err
			}
			args[i] = token[:j+2] + resolved
			return false, false, newBase, nil
		case optScript:
			rest := cluster[j+1:]
			if rest == "" {
				if i+1 >= len(args) {
					return true, false, newBase, nil
				}
				if err := setScriptArgument(args, i+1, base, spec.optionalScript); err != nil {
					return false, false, newBase, err
				}
				return true, false, newBase, nil
			}
			path, exists, err := statCommandPath(base, rest)
			if err != nil {
				return false, false, newBase, err
			}
			if exists {
				plain, err := runpkg.PlainPath(path)
				if err != nil {
					return false, false, newBase, err
				}
				args[i] = token[:j+2] + plain
			} else if !spec.optionalScript {
				if _, err := plainCommandPath(base, rest); err != nil {
					return false, false, newBase, err
				}
			}
			return true, false, newBase, nil
		}
	}
	return false, false, newBase, nil
}

func resolveWrapper(name string, command []string, base string, depth int) ([]string, bool, error) {
	args := command[1:]
	switch name {
	case "env", "genv":
		resolved, err := resolveEnv(command, args, base, depth)
		return resolved, true, err
	case "busybox", "toybox":
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			return command, true, nil
		}
		resolved, err := resolveCommand(args, base, depth+1)
		if err != nil {
			return nil, true, err
		}
		return append([]string{command[0]}, resolved...), true, nil
	case "nohup", "gnohup":
		index, err := optionWrapperCommandIndex(args, wrapperOptionSpec{
			long:      longOptions([]string{"help", "version"}, nil, nil, nil, nil),
			stopFlags: map[string]bool{"help": true, "version": true},
		})
		if err != nil || index < 0 {
			return command, true, err
		}
		return resolveWrapped(command, args, index, base, depth)
	case "timeout", "gtimeout":
		index, err := timeoutCommandIndex(args)
		if err != nil {
			return nil, true, err
		}
		if index < 0 {
			return command, true, nil
		}
		return resolveWrapped(command, args, index, base, depth)
	case "nice", "gnice":
		index, err := niceCommandIndex(args)
		if err != nil {
			return nil, true, err
		}
		if index < 0 {
			return command, true, nil
		}
		return resolveWrapped(command, args, index, base, depth)
	case "ionice", "gionice":
		index, err := optionWrapperCommandIndex(args, wrapperOptionSpec{
			short: map[byte]optionKind{'c': optValue, 'n': optValue, 'p': optValue, 'P': optValue, 'u': optValue, 't': optFlag},
			long: longOptions(
				[]string{"ignore", "help", "version"},
				[]string{"class", "classdata", "pid", "pgid", "uid"},
				nil,
				nil,
				nil,
			),
			stopFlags: map[string]bool{"help": true, "version": true},
		})
		if err != nil || index < 0 {
			return command, true, err
		}
		return resolveWrapped(command, args, index, base, depth)
	case "stdbuf", "gstdbuf":
		index, err := optionWrapperCommandIndex(args, wrapperOptionSpec{
			short: map[byte]optionKind{'i': optValue, 'o': optValue, 'e': optValue},
			long: longOptions(
				[]string{"help", "version"},
				[]string{"input", "output", "error"},
				nil,
				nil,
				nil,
			),
			stopFlags: map[string]bool{"help": true, "version": true},
		})
		if err != nil || index < 0 {
			return command, true, err
		}
		return resolveWrapped(command, args, index, base, depth)
	case "setsid", "gsetsid":
		index, err := optionWrapperCommandIndex(args, wrapperOptionSpec{
			short: map[byte]optionKind{'c': optFlag, 'f': optFlag, 'w': optFlag},
			long: longOptions(
				[]string{"ctty", "fork", "wait", "help", "version"},
				nil, nil, nil, nil,
			),
			stopFlags: map[string]bool{"help": true, "version": true},
		})
		if err != nil || index < 0 {
			return command, true, err
		}
		return resolveWrapped(command, args, index, base, depth)
	case "sudo":
		resolved, err := resolveSudo(command, args, base, depth)
		return resolved, true, err
	case "doas":
		index, err := optionWrapperCommandIndex(args, wrapperOptionSpec{
			short: map[byte]optionKind{'A': optFlag, 'n': optFlag, 's': optFlag, 'L': optFlag, 'C': optValue, 'u': optValue},
			long:  map[string]optionKind{},
		})
		if err != nil || index < 0 {
			return command, true, err
		}
		return resolveWrapped(command, args, index, base, depth)
	}
	return nil, false, nil
}

func sudoOptionSpec() wrapperOptionSpec {
	return wrapperOptionSpec{
		short: map[byte]optionKind{
			'u': optValue, 'g': optValue, 'h': optValue, 'p': optValue, 'C': optValue, 'D': optValue,
			'R': optValue, 'T': optValue, 'U': optValue, 'r': optValue, 't': optValue, 'a': optValue,
			'A': optFlag, 'b': optFlag, 'E': optFlag, 'e': optFlag, 'H': optFlag, 'i': optFlag,
			'K': optFlag, 'k': optFlag, 'l': optFlag, 'n': optFlag, 'N': optFlag, 'P': optFlag,
			'S': optFlag, 's': optFlag, 'V': optFlag, 'v': optFlag,
		},
		long: longOptions(
			[]string{"set-home", "login", "non-interactive", "stdin", "background", "edit", "list", "validate", "version", "help", "reset-timestamp", "remove-timestamp", "shell", "askpass"},
			[]string{"user", "group", "host", "prompt", "close-from", "chdir", "chroot", "command-timeout", "other-user", "role", "type", "auth-type"},
			nil, nil, nil,
		),
		stopFlags: map[string]bool{"help": true, "version": true},
	}
}

func resolveSudo(command, args []string, base string, depth int) ([]string, error) {
	spec := sudoOptionSpec()
	newBase := base
	i := 0
	for i < len(args) {
		arg := args[i]
		if arg == "--" {
			i++
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			break
		}
		if strings.HasPrefix(arg, "--") {
			name, value, hasValue := strings.Cut(arg[2:], "=")
			name = strings.ToLower(name)
			if spec.stopFlags[name] {
				return command, nil
			}
			kind := spec.long[name]
			if kind == optValue {
				if !hasValue {
					if i+1 >= len(args) {
						break
					}
					value = args[i+1]
					i++
				}
				if name == "chdir" {
					dir, err := plainCommandPath(base, value)
					if err != nil {
						return nil, err
					}
					newBase = dir
				} else if name == "chroot" {
					if _, err := plainCommandPath(base, value); err != nil {
						return nil, err
					}
				}
			}
			i++
			continue
		}
		cluster := arg[1:]
		consumed := false
		for j := 0; j < len(cluster); j++ {
			kind := spec.short[cluster[j]]
			if kind != optValue {
				continue
			}
			value := cluster[j+1:]
			if value == "" {
				if i+1 >= len(args) {
					break
				}
				value = args[i+1]
				consumed = true
			}
			if cluster[j] == 'D' {
				dir, err := plainCommandPath(base, value)
				if err != nil {
					return nil, err
				}
				newBase = dir
			} else if cluster[j] == 'R' {
				if _, err := plainCommandPath(base, value); err != nil {
					return nil, err
				}
			}
			break
		}
		i++
		if consumed {
			i++
		}
	}
	if i >= len(args) {
		return command, nil
	}
	resolved, _, err := resolveWrapped(command, args, i, newBase, depth)
	return resolved, err
}

func resolveWrapped(command, args []string, index int, base string, depth int) ([]string, bool, error) {
	inner, err := resolveCommand(args[index:], base, depth+1)
	if err != nil {
		return nil, true, err
	}
	resolved := make([]string, 0, index+1+len(inner))
	resolved = append(resolved, command[0])
	resolved = append(resolved, args[:index]...)
	resolved = append(resolved, inner...)
	return resolved, true, nil
}

type wrapperOptionSpec struct {
	short     map[byte]optionKind
	long      map[string]optionKind
	stopFlags map[string]bool
}

func optionWrapperCommandIndex(args []string, spec wrapperOptionSpec) (int, error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return i + 1, nil
			}
			return -1, nil
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			return i, nil
		}
		if strings.HasPrefix(arg, "--") {
			name, _, _ := strings.Cut(arg[2:], "=")
			name = strings.ToLower(name)
			if spec.stopFlags[name] {
				return -1, nil
			}
			if spec.long[name] == optValue && !strings.ContainsRune(arg, '=') {
				i++
			}
			continue
		}
		cluster := arg[1:]
		for j := 0; j < len(cluster); j++ {
			kind := spec.short[cluster[j]]
			if kind == optValue {
				if j == len(cluster)-1 {
					i++
				}
				break
			}
		}
	}
	return -1, nil
}

func timeoutCommandIndex(args []string) (int, error) {
	index, err := optionWrapperCommandIndex(args, wrapperOptionSpec{
		short: map[byte]optionKind{'s': optValue, 'k': optValue, 'v': optFlag},
		long: longOptions(
			[]string{"preserve-status", "foreground", "verbose", "help", "version"},
			[]string{"signal", "kill-after"},
			nil, nil, nil,
		),
		stopFlags: map[string]bool{"help": true, "version": true},
	})
	if err != nil || index < 0 {
		return index, err
	}
	// Skip the duration operand.
	if index+1 >= len(args) {
		return -1, nil
	}
	return index + 1, nil
}

func niceCommandIndex(args []string) (int, error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return i + 1, nil
			}
			return -1, nil
		}
		if arg == "--help" || arg == "--version" {
			return -1, nil
		}
		if strings.HasPrefix(arg, "--adjustment=") {
			continue
		}
		if arg == "--adjustment" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "-n") {
			if arg == "-n" {
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			// Old-style numeric adjustment (-5), or a short option cluster.
			continue
		}
		return i, nil
	}
	return -1, nil
}

func resolveEnv(command, args []string, base string, depth int) ([]string, error) {
	if depth > 16 {
		return nil, errors.New("run command wrapper nesting is too deep")
	}
	newBase := base
	splitString := ""
	i := 0
	for i < len(args) {
		arg := args[i]
		if arg == "--" {
			i++
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			break
		}
		if strings.HasPrefix(arg, "--") {
			name, value, hasValue := strings.Cut(arg[2:], "=")
			name = strings.ToLower(name)
			switch name {
			case "ignore-environment", "null", "debug", "list-signal-handling":
				i++
				continue
			case "help", "version":
				return command, nil
			case "unset", "chdir", "split-string":
				if !hasValue {
					if i+1 >= len(args) {
						return command, nil
					}
					value = args[i+1]
					i++
				}
				i++
				if name == "unset" {
					continue
				}
				if name == "chdir" {
					dir, err := plainCommandPath(newBase, value)
					if err != nil {
						return nil, err
					}
					newBase = dir
					continue
				}
				splitString = value
				continue
			default:
				i++
				continue
			}
		}
		cluster := arg[1:]
		consumed := false
		for j := 0; j < len(cluster); j++ {
			switch cluster[j] {
			case 'i', '0', 'v':
				continue
			case 'u', 'C', 'S':
				value := cluster[j+1:]
				if value == "" {
					if i+1 >= len(args) {
						return command, nil
					}
					value = args[i+1]
					consumed = true
				}
				if cluster[j] == 'C' {
					dir, err := plainCommandPath(newBase, value)
					if err != nil {
						return nil, err
					}
					newBase = dir
				} else if cluster[j] == 'S' {
					splitString = value
				}
				j = len(cluster)
			}
		}
		i++
		if consumed {
			i++
		}
	}
	for i < len(args) && isEnvAssignment(args[i]) {
		i++
	}
	if splitString != "" {
		if strings.Contains(splitString, "${") {
			return nil, fmt.Errorf("cannot validate script paths with variable expansion in env split string")
		}
		words, err := splitShellWords(splitString)
		if err != nil {
			return nil, fmt.Errorf("cannot parse env split string: %w", err)
		}
		inner := append(words, args[i:]...)
		if len(inner) > 0 {
			// env applies options and assignments from the split string itself.
			synthetic := append([]string{command[0]}, inner...)
			if _, err := resolveEnv(synthetic, inner, newBase, depth+1); err != nil {
				return nil, err
			}
		}
		return command, nil
	}
	if i >= len(args) {
		return command, nil
	}
	resolved, err := resolveCommand(args[i:], newBase, depth+1)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, i+1+len(resolved))
	result = append(result, command[0])
	result = append(result, args[:i]...)
	result = append(result, resolved...)
	return result, nil
}

func isEnvAssignment(arg string) bool {
	name, _, ok := strings.Cut(arg, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func splitShellWords(value string) ([]string, error) {
	var words []string
	var word strings.Builder
	haveWord := false
	quote := rune(0)
	escaped := false
	for _, r := range value {
		if escaped {
			word.WriteRune(r)
			haveWord = true
			escaped = false
			continue
		}
		if quote == '\'' {
			if r == '\'' {
				quote = 0
			} else {
				word.WriteRune(r)
			}
			haveWord = true
			continue
		}
		if quote == '"' {
			switch r {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				word.WriteRune(r)
			}
			haveWord = true
			continue
		}
		switch {
		case r == '\\':
			escaped = true
			haveWord = true
		case r == '\'' || r == '"':
			quote = r
			haveWord = true
		case unicode.IsSpace(r):
			if haveWord {
				words = append(words, word.String())
				word.Reset()
				haveWord = false
			}
		default:
			word.WriteRune(r)
			haveWord = true
		}
	}
	if escaped || quote != 0 {
		return nil, errors.New("unterminated quote or escape")
	}
	if haveWord {
		words = append(words, word.String())
	}
	return words, nil
}
