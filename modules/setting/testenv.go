// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/hanzoai/git/modules/auth/password/hash"
	"github.com/hanzoai/git/modules/log"
	"github.com/hanzoai/git/modules/util"

	"github.com/kballard/go-shellquote"
)

var gitTestSourceRoot *string // intentionally use a pointer to make sure the uninitialized access panics

func GetGitTestSourceRoot() string {
	return *gitTestSourceRoot
}

func detectGitTestRoot() string {
	_, filename, _, _ := runtime.Caller(0)
	gitRoot := filepath.Dir(filepath.Dir(filepath.Dir(filename)))
	fixturesDir := filepath.Join(gitRoot, "models", "fixtures")
	if _, err := os.Stat(fixturesDir); err != nil {
		panic("in forge source code directory, fixtures directory not found: " + fixturesDir)
	}
	return gitRoot
}

func SetupGitTestEnv() {
	if gitTestSourceRoot != nil {
		return // already initialized
	}

	IsInTesting = true

	log.OsExiter = func(code int) {
		if code != 0 {
			// Non-zero exit code (log.Fatal) shouldn't occur during testing, if it happens:
			// * Show a full stacktrace for more details.
			// * If the "log.Fatal" is abused in tests, should fix.
			panic(fmt.Errorf("non-zero exit code during testing: %d", code))
		}
		os.Exit(0)
	}

	initRoot := func() string {
		gitRoot := os.Getenv("GIT_TEST_ROOT")
		if gitRoot == "" {
			gitRoot = detectGitTestRoot()
		}
		gitTestSourceRoot = &gitRoot
		return gitRoot
	}
	gitRoot := initRoot()

	initPaths := func() {
		// need to load assets (options, public) from the source code directory for testing
		StaticRootPath = gitRoot
		// during testing, the AppPath must point to the pre-built daemon in the source root
		// it needs to be called by git hooks, so it must match the Makefile's EXECUTABLE
		AppPath = filepath.Join(gitRoot, "gitd") + util.Iif(IsWindows, ".exe", "")
	}

	initConf := func() string {
		// conf (GIT_CONF) must be relative because it is used in the git hooks as "$GIT_ROOT/$GIT_CONF"
		conf := os.Getenv("GIT_TEST_CONF")
		if conf == "" {
			// if no GIT_TEST_CONF, then it is in unit test, use a temp (non-existing / empty) config file
			// do not really use such config file, the test can run concurrently, using the same config file will cause data-race between tests
			conf = "custom/conf/app-test-tmp.ini"
			customConfBuiltin = filepath.Join(AppWorkPath, conf)
			CustomConf = customConfBuiltin
			_ = os.Remove(CustomConf)
		} else {
			// CustomConf must be absolute path to make tests pass.
			// At the moment, GIT_TEST_CONF is always in our source root
			CustomConf = filepath.Join(gitRoot, conf)
		}
		return conf
	}

	cleanUpEnv := func() {
		// also unset unnecessary env vars for testing (only keep "GIT_TEST_*" ones)
		UnsetUnnecessaryEnvVars()
		for _, env := range os.Environ() {
			if strings.HasPrefix(env, "GIT_") || (strings.HasPrefix(env, "GIT_") && !strings.HasPrefix(env, "GIT_TEST_")) {
				k, _, _ := strings.Cut(env, "=")
				_ = os.Unsetenv(k)
			}
		}
	}

	initWorkPathAndConfig := func() {
		// init paths and config system for testing
		getTestEnv := func(key string) string { return "" }
		InitWorkPathAndCommonConfig(getTestEnv, ArgWorkPathAndCustomConf{CustomConf: CustomConf})

		if err := PrepareAppDataPath(); err != nil {
			log.Fatal("Can not prepare APP_DATA_PATH: %v", err)
		}

		// register the dummy hash algorithm function used in the test fixtures
		_ = hash.Register("dummy", hash.NewDummyHasher)
		PasswordHashAlgo, _ = hash.SetDefaultPasswordHashAlgorithm("dummy")
	}

	initPaths()
	conf := initConf()
	cleanUpEnv()
	initWorkPathAndConfig()

	if RepoRootPath == "" || AppDataPath == "" {
		panic("SetupGitTestEnv failed, paths are not initialized")
	}

	// TODO: some git repo hooks (test fixtures) still use these env variables, need to be refactored in the future
	_ = os.Setenv("GIT_ROOT", gitRoot)
	_ = os.Setenv("GIT_CONF", conf) // test fixture git hooks use "$GIT_ROOT/$GIT_CONF" in their scripts
}

func PrepareIntegrationTestConfig() error {
	testRoot := detectGitTestRoot()
	isInCI := os.Getenv("CI") != ""
	testDatabase := os.Getenv("GIT_TEST_DATABASE")
	if testDatabase == "" {
		if isInCI {
			return errors.New("GIT_TEST_DATABASE environment variable not set")
		}
		// for local development, default to sqlite. CI needs to explicitly set a database to avoid unexpected results
		testDatabase = "sqlite"
		_, _ = fmt.Fprintf(os.Stderr, "Environment variable GIT_TEST_DATABASE not set - defaulting to %s\n", testDatabase)
	}

	_ = os.Setenv("GIT_TEST_ROOT", testRoot)
	_ = os.Setenv("GIT_TEST_CONF", filepath.Join("tests", testDatabase+".ini"))

	workPath := filepath.Join(testRoot, "tests/integration/forge-integration-"+testDatabase)
	if err := os.MkdirAll(workPath, 0o755); err != nil {
		return err
	}

	confFile := filepath.Join(testRoot, "tests", testDatabase+".ini")
	tmplBuf, err := os.ReadFile(confFile + ".tmpl")
	if err != nil {
		return err
	}
	tmpl := string(tmplBuf)
	envVars, err := shellquote.Split(os.Getenv("MAKEFILE_VARS"))
	if err != nil {
		return err
	}
	envVarMap := map[string]string{
		"TEST_WORK_PATH": workPath,
		"TEST_LOGGER":    "test,file",
	}
	for _, env := range append(os.Environ(), envVars...) {
		k, v, _ := strings.Cut(env, "=")
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		envVarMap[k] = v
	}
	for k, v := range envVarMap {
		tmpl = strings.ReplaceAll(tmpl, fmt.Sprintf("{{%s}}", k), v)
	}
	err = os.WriteFile(confFile, []byte(tmpl), 0o644)
	return err
}
