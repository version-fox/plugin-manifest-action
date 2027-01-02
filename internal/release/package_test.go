/*
 *    Copyright 2026 Han Li and contributors
 *
 *    Licensed under the Apache License, Version 2.0 (the "License");
 *    you may not use this file except in compliance with the License.
 *    You may obtain a copy of the License at
 *
 *      http://www.apache.org/licenses/LICENSE-2.0
 *
 *    Unless required by applicable law or agreed to in writing, software
 *    distributed under the License is distributed on an "AS IS" BASIS,
 *    WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *    See the License for the specific language governing permissions and
 *    limitations under the License.
 */

package release

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"metadata.lua":                  "PLUGIN = {}\nPLUGIN.name = \"example\"\nPLUGIN.version = \"1.0.0\"\nPLUGIN.homepage = \"https://example.com\"\nPLUGIN.license = \"Apache 2.0\"\nPLUGIN.description = \"Example\"\nPLUGIN.notes = {}\nPLUGIN.legacyFilenames = {\".example-version\"}\n",
		"hooks/available.lua":           "function PLUGIN:Available(ctx) return {} end\n",
		"hooks/pre_install.lua":         "function PLUGIN:PreInstall(ctx) return {} end\n",
		"hooks/env_keys.lua":            "function PLUGIN:EnvKeys(ctx) return {} end\n",
		"lib/data.json":                 "{\"resource\":true}\n",
		"LICENSE":                       "Example license\n",
		"README.md":                     "Development documentation\n",
		"Injection.lua":                 "this is an IDE hint, not runtime code",
		".github/workflows/publish.yml": "development workflow\n",
	}
	for name, data := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestBuildRejectsVersionMismatch(t *testing.T) {
	_, err := Build(fixture(t), t.TempDir(), "version-fox/vfox-example", "1.0.1")
	if err == nil || !strings.Contains(err.Error(), "metadata version") {
		t.Fatalf("expected metadata/tag mismatch to fail, got %v", err)
	}
}

func TestBuildIgnoresNestedGitMetadata(t *testing.T) {
	root := fixture(t)
	clean, err := Build(root, t.TempDir(), "version-fox/vfox-example", "")
	if err != nil {
		t.Fatal(err)
	}
	// The submodule's .git file sorts before lib/data.json, which must still be packed.
	for _, name := range []string{"lib/.git", "bin/vendor/.git/config", "hooks/dependency/.GiT/HEAD"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("git metadata\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	withGit, err := Build(root, t.TempDir(), "version-fox/vfox-example", "")
	if err != nil {
		t.Fatal(err)
	}
	if withGit.SHA256 != clean.SHA256 {
		t.Fatal("nested Git metadata changed the plugin archive")
	}
}

func TestBuildDeterministicAndConsistent(t *testing.T) {
	root := fixture(t)
	first, err := Build(root, t.TempDir(), "version-fox/vfox-example", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	second, err := Build(root, t.TempDir(), "version-fox/vfox-example", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(first.Archive)
	b, _ := os.ReadFile(second.Archive)
	if !bytes.Equal(a, b) {
		t.Fatal("rebuilding identical source changed the archive")
	}
	zr, err := zip.OpenReader(first.Archive)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	files := map[string]bool{}
	for _, f := range zr.File {
		files[f.Name] = true
	}
	for _, name := range []string{"metadata.lua", "hooks/available.lua", "lib/data.json", "LICENSE"} {
		if !files[name] {
			t.Errorf("runtime file missing: %s", name)
		}
	}
	for _, name := range []string{"README.md", "Injection.lua", ".github/workflows/publish.yml"} {
		if files[name] {
			t.Errorf("development file included: %s", name)
		}
	}
	data, _ := os.ReadFile(first.Manifest)
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest["version"] != "1.0.0" || manifest["downloadUrl"] != "https://github.com/version-fox/vfox-example/releases/download/v1.0.0/vfox-example-1.0.0.zip" {
		t.Fatalf("inconsistent manifest: %s", data)
	}
	if notes, ok := manifest["notes"].([]any); !ok || len(notes) != 0 {
		t.Fatalf("notes must remain an array: %s", data)
	}
	if manifest["sha256"] != first.SHA256 {
		t.Fatal("manifest checksum differs from archive")
	}
}

func TestBuildKeepsLuaHashLinesInArchive(t *testing.T) {
	root := fixture(t)
	if err := os.Mkdir(filepath.Join(root, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"hooks/available.lua": "# comment\r\nfunction PLUGIN:Available(ctx) return {} end\r\n",
		"lib/tool.lua":        "#!/usr/bin/env lua\nreturn {}\n",
		"bin/helper.lua":      "#!/usr/bin/env lua\nprint('hello')\n",
	}
	for name, source := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(source), 0644); err != nil {
			t.Fatal(err)
		}
	}

	bundle, err := Build(root, t.TempDir(), "version-fox/vfox-example", "")
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(bundle.Archive)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for name, want := range files {
		got, err := fs.ReadFile(archive, name)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

func TestBuildReportsLuaErrorsAfterHash(t *testing.T) {
	for _, tc := range []struct{ source, location string }{
		{"#!/usr/bin/env lua\n# another line\nreturn {}\n", "line:2"},
		{"#", "line:1"},
		{"#!/usr/bin/env lua", "at EOF"},
	} {
		root := fixture(t)
		if err := os.WriteFile(filepath.Join(root, "lib", "tool.lua"), []byte(tc.source), 0644); err != nil {
			t.Fatal(err)
		}
		_, err := Build(root, t.TempDir(), "version-fox/vfox-example", "")
		if err == nil || !strings.Contains(err.Error(), "lib/tool.lua "+tc.location) {
			t.Errorf("%q: expected Lua error with %s, got %v", tc.source, tc.location, err)
		}
	}
}

func TestValidationRejectsBrokenPlugin(t *testing.T) {
	for _, tc := range []struct {
		name, file, content string
		remove              bool
	}{
		{"missing hook", "hooks/pre_install.lua", "", true},
		{"invalid syntax", "hooks/available.lua", "function broken(", false},
		{"missing method", "hooks/available.lua", "-- function PLUGIN:Available(ctx) end\nreturn {}", false},
		{"invalid metadata", "metadata.lua", "PLUGIN = {version = '1.0.0'}", false},
		{"ambiguous entrypoint", "main.lua", "PLUGIN = {}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			path := filepath.Join(root, tc.file)
			if tc.remove {
				_ = os.Remove(path)
			} else {
				_ = os.WriteFile(path, []byte(tc.content), 0644)
			}
			if _, err := Build(root, t.TempDir(), "version-fox/vfox-example", ""); err == nil {
				t.Fatal("invalid plugin accepted")
			}
		})
	}
}

func TestBuildRejectsCaseVariantHooks(t *testing.T) {
	root := fixture(t)
	// Rename through a distinct intermediate name: case-only renames are
	// not guaranteed to update the stored spelling on every filesystem.
	hooks := filepath.Join(root, "hooks")
	temporary := filepath.Join(root, "hook-rename")
	if err := os.Rename(hooks, temporary); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temporary, filepath.Join(root, "Hooks")); err != nil {
		t.Fatal(err)
	}
	// On a case-insensitive filesystem the initial hook stat succeeds, so
	// this exercises the archive's exact-name guard. On a case-sensitive
	// filesystem the earlier required-hook check must reject it instead.
	want := "required runtime file hooks/available.lua is missing from package"
	if _, err := os.Stat(filepath.Join(hooks, "available.lua")); os.IsNotExist(err) {
		want = "required hook hooks/available.lua is missing"
	} else if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "dist")
	if _, err := Build(root, out, "version-fox/vfox-example", ""); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("expected %q, got %v", want, err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("invalid source created output directory: %v", err)
	}
}

func TestBuildThroughLinkedSource(t *testing.T) {
	root := fixture(t)
	dir := t.TempDir()
	link := filepath.Join(dir, "plugin-link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	chain := filepath.Join(dir, "chain")
	if err := os.Symlink(link, chain); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(dir, "parent-link")
	if err := os.Symlink(filepath.Dir(root), parent); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{link, chain, filepath.Join(parent, filepath.Base(root))} {
		t.Run(filepath.Base(source), func(t *testing.T) {
			assertSamePluginBundle(t, source, root)
		})
	}
}

func assertSamePluginBundle(t *testing.T, source, root string) {
	t.Helper()
	actual, err := Build(source, t.TempDir(), "version-fox/vfox-example", "")
	if err != nil {
		t.Fatal(err)
	}
	expected, err := Build(root, t.TempDir(), "version-fox/vfox-example", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{actual.Archive, expected.Archive}, {actual.Manifest, expected.Manifest}} {
		a, err := os.ReadFile(pair[0])
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(pair[1])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("linked source changed %s", filepath.Base(pair[0]))
		}
	}
}

func TestBuildThroughLinkedSourceStillRejectsRuntimeLink(t *testing.T) {
	root := fixture(t)
	link := filepath.Join(t.TempDir(), "plugin-link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "metadata.lua"), filepath.Join(root, "lib/link.lua")); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if _, err := Build(link, out, "version-fox/vfox-example", ""); err == nil {
		t.Fatal("runtime symlink accepted through linked source")
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 0 {
		t.Fatalf("invalid source produced artifacts: %v, %v", entries, err)
	}
}

func TestBuildRejectsSymlink(t *testing.T) {
	root := fixture(t)
	if err := os.Symlink(filepath.Join(root, "metadata.lua"), filepath.Join(root, "lib/link.lua")); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(root, t.TempDir(), "version-fox/vfox-example", ""); err == nil {
		t.Fatal("symlink accepted")
	}
}

func TestUpdateVersionPreservesOtherMetadata(t *testing.T) {
	root := fixture(t)
	if err := UpdateVersion(root, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	meta, err := ReadMetadata(root)
	if err != nil {
		t.Fatal(err)
	}
	if meta["version"] != "1.2.3" || meta["name"] != "example" {
		t.Fatalf("wrong metadata: %#v", meta)
	}
	if _, err := Build(root, t.TempDir(), "version-fox/vfox-example", "1.2.3"); err != nil {
		t.Fatal(err)
	}
}

func TestReadMetadataPluginName(t *testing.T) {
	for _, tc := range []struct {
		name  string
		valid bool
	}{
		{"a", true}, {"My-Tool2", true}, {"my_tool", true},
		{"7zip", false}, {"my.tool", false}, {"-tool", false}, {"_tool", false},
		{"my tool", false}, {"tool\n", false}, {"café", false},
	} {
		root := t.TempDir()
		source := fmt.Sprintf(`PLUGIN = {name = %q, version = "1.0.0",
			homepage = "https://example.com", license = "MIT", description = "test"}`, tc.name)
		if err := os.WriteFile(filepath.Join(root, "metadata.lua"), []byte(source), 0644); err != nil {
			t.Fatal(err)
		}
		meta, err := ReadMetadata(root)
		if tc.valid {
			if err != nil || meta["name"] != tc.name {
				t.Errorf("name %q: got %v, %v", tc.name, meta, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "PLUGIN.name") {
			t.Errorf("name %q: expected a PLUGIN.name error, got %v", tc.name, err)
		}
	}
}

func TestStableVersionValidation(t *testing.T) {
	for _, s := range []string{"v1.2.3", "1.2", "01.2.3", "1.2.3-beta.1", "1.2.3\n", "1.2.3;echo bad"} {
		if _, err := ParseVersion(s); err == nil {
			t.Errorf("invalid version accepted: %q", s)
		}
	}
	if c, err := CompareVersions("1.10.0", "1.9.99"); err != nil || c <= 0 {
		t.Fatalf("numeric comparison failed: %d, %v", c, err)
	}
}

func helperFixture(t *testing.T, mode os.FileMode) string {
	t.Helper()
	root := fixture(t)
	path := filepath.Join(root, "bin", "helper")
	if err := os.Mkdir(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("helper"), mode); err != nil {
		t.Fatal(err)
	}
	return root
}

func checkDiskMode(t *testing.T, root string) {
	t.Helper()
	info, err := os.Stat(filepath.Join(root, "bin", "helper"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := Build(root, t.TempDir(), "version-fox/vfox-example", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(bundle.Archive)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	entry, err := fs.Stat(archive, "bin/helper")
	if err != nil {
		t.Fatal(err)
	}
	want := os.FileMode(0644)
	if info.Mode().Perm()&0111 != 0 {
		want = 0755
	}
	if entry.Mode().Perm() != want {
		t.Fatalf("source mode %v, archived mode %v, want %v", info.Mode(), entry.Mode(), want)
	}
}

func TestBuildWithoutGitUsesFileMode(t *testing.T) {
	root := helperFixture(t, 0755)
	testGit(t, root, "init")
	t.Setenv("PATH", t.TempDir())
	checkDiskMode(t, root)
}

func TestBuildOutsideCheckoutUsesFileMode(t *testing.T) {
	checkDiskMode(t, helperFixture(t, 0755))
}

func TestBuildIgnoresUnmergedExecutableStages(t *testing.T) {
	root := helperFixture(t, 0644)
	testGit(t, root, "init")
	oid := testGit(t, root, "hash-object", "-w", "--", "bin/helper")
	// Install only conflict stages. None of them is a resolved mode.
	cmd := exec.Command("git", "update-index", "--index-info")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(
		"100755 " + oid + " 1\tbin/helper\n" +
			"100755 " + oid + " 2\tbin/helper\n" +
			"100755 " + oid + " 3\tbin/helper\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git update-index: %v: %s", err, out)
	}
	checkDiskMode(t, root)
}

func TestBuildReportsUnreadableIndex(t *testing.T) {
	root := helperFixture(t, 0644)
	testGit(t, root, "init")
	if err := os.WriteFile(filepath.Join(root, ".git", "index"), []byte("invalid index"), 0600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	plugin := filepath.Join(sub, "plugin")
	if err := os.CopyFS(plugin, os.DirFS(helperFixture(t, 0644))); err != nil {
		t.Fatal(err)
	}
	// The link's own ancestors have no .git, but the plugin's do.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(sub, link); err != nil {
		t.Fatal(err)
	}

	for _, source := range []string{root, plugin, filepath.Join(link, "plugin")} {
		out := t.TempDir()
		_, err := Build(source, out, "version-fox/vfox-example", "1.0.0")
		if err == nil || !strings.Contains(err.Error(), "git ls-files") {
			t.Errorf("%s: expected git ls-files failure, got %v", source, err)
		}
		if files, err := os.ReadDir(out); err != nil || len(files) != 0 {
			t.Errorf("%s: expected no release files, got %v, err %v", source, files, err)
		}
	}
}

// A checked-out submodule has a gitlink in the parent and its own
// index. Only the index distinguishes these two files on Windows.
func addSubmodule(t *testing.T, parent, path string) string {
	t.Helper()
	dir := filepath.Join(parent, path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "init", "--separate-git-dir", t.TempDir())
	for _, file := range []string{"tool", "data"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(file), 0644); err != nil {
			t.Fatal(err)
		}
	}
	testGit(t, dir, "add", "--chmod=+x", "tool")
	testGit(t, dir, "add", "--chmod=-x", "data")
	testGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "Helpers")
	oid := testGit(t, dir, "rev-parse", "HEAD")
	testGit(t, parent, "update-index", "--add", "--cacheinfo", "160000", oid, path)
	return dir
}

func TestBuildKeepsSubmoduleBinModes(t *testing.T) {
	for _, name := range []string{"bin", "bin/vendor tools"} {
		t.Run(name, func(t *testing.T) {
			root := fixture(t)
			testGit(t, root, "init")
			sub := addSubmodule(t, root, name)
			addSubmodule(t, sub, "nested")
			// An uninitialized sibling can be missing or an empty directory.
			oid := testGit(t, sub, "rev-parse", "HEAD")
			for _, path := range []string{"absent", "empty"} {
				testGit(t, sub, "update-index", "--add", "--cacheinfo", "160000", oid, path)
			}
			if err := os.Mkdir(filepath.Join(sub, "empty"), 0755); err != nil {
				t.Fatal(err)
			}
			checkSubmoduleModes(t, root, name)
		})
	}
}

func checkSubmoduleModes(t *testing.T, root, name string) {
	t.Helper()
	bundle, err := Build(root, t.TempDir(), "version-fox/vfox-example", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(bundle.Archive)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for _, dir := range []string{name, name + "/nested"} {
		for file, want := range map[string]os.FileMode{"tool": 0755, "data": 0644} {
			info, err := fs.Stat(archive, dir+"/"+file)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != want {
				t.Errorf("%s/%s: mode %04o, want %04o", dir, file, got, want)
			}
		}
	}
}

func TestParentGitSetting(t *testing.T) {
	for _, name := range []string{"git_dir", "Git_Work_Tree", "git_index_file", "Git_Common_Dir"} {
		if !parentGitSetting(name + "=parent") {
			t.Errorf("inherited %s", name)
		}
	}
	if parentGitSetting("GIT_INDEX_VERSION=4") || parentGitSetting("KEEP=GIT_DIR") {
		t.Error("removed an unrelated setting")
	}
}

func TestBuildSubmoduleInGitHook(t *testing.T) {
	root := fixture(t)
	testGit(t, root, "init")
	sub := addSubmodule(t, root, "bin/sub")
	addSubmodule(t, sub, "nested")
	for _, env := range []struct{ name, value string }{
		{"GIT_INDEX_FILE", ".git/index"},
		{"git_index_file", ".git/index"},
		{"GIT_DIR", filepath.Join(root, ".git")},
		{"GIT_WORK_TREE", root},
		// The parent's .git is a directory, but the submodule's is a file.
		{"GIT_COMMON_DIR", ".git"},
	} {
		t.Run(env.name, func(t *testing.T) {
			t.Setenv(env.name, env.value)
			checkSubmoduleModes(t, root, "bin/sub")
		})
	}
}

// Only the parent is trusted. Git must check the submodule independently.
func TestBuildReportsRefusedSubmodule(t *testing.T) {
	root := fixture(t)
	testGit(t, root, "init")
	addSubmodule(t, root, "bin/sub")
	config := filepath.Join(t.TempDir(), "gitconfig")
	testGit(t, root, "config", "--file", config, "safe.directory", testGit(t, root, "rev-parse", "--show-toplevel"))
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	_, err := Build(root, t.TempDir(), "version-fox/vfox-example", "1.0.0")
	if err == nil || !strings.Contains(err.Error(), "submodule bin/sub") || !strings.Contains(err.Error(), "dubious ownership") {
		t.Fatalf("expected Git to refuse the submodule, got %v", err)
	}
}

func TestBuildReportsUnreadableSubmodule(t *testing.T) {
	root := fixture(t)
	testGit(t, root, "init")
	sub := addSubmodule(t, root, "bin/sub")
	link := filepath.Join(sub, ".git")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".git", link); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}
	_, err := Build(root, t.TempDir(), "version-fox/vfox-example", "1.0.0")
	if err == nil || !strings.Contains(err.Error(), filepath.Join("bin", "sub", ".git")) {
		t.Fatalf("expected a stat error for %s, got %v", link, err)
	}
}

func TestBuildPackagesFileReplacingSubmodule(t *testing.T) {
	for _, name := range []string{"bin/helper", "bin/helper/sub"} {
		t.Run(name, func(t *testing.T) {
			root := fixture(t)
			testGit(t, root, "init")
			addSubmodule(t, root, name)
			dir := filepath.Join(root, "bin", "helper")
			if err := os.Rename(dir, filepath.Join(t.TempDir(), "helper")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dir, []byte("file"), 0644); err != nil {
				t.Fatal(err)
			}
			checkDiskMode(t, root)
		})
	}
}

func TestBuildReportsBrokenSubmodule(t *testing.T) {
	for _, state := range []string{"empty .git", "corrupt index"} {
		t.Run(state, func(t *testing.T) {
			root := fixture(t)
			testGit(t, root, "init")
			sub := addSubmodule(t, root, "bin/sub")
			if state == "empty .git" {
				gitFile := filepath.Join(sub, ".git")
				if err := os.Remove(gitFile); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(gitFile, 0755); err != nil {
					t.Fatal(err)
				}
			} else {
				dir := testGit(t, sub, "rev-parse", "--absolute-git-dir")
				if err := os.WriteFile(filepath.Join(dir, "index"), []byte("invalid index"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := Build(root, t.TempDir(), "version-fox/vfox-example", "1.0.0")
			if err == nil || !strings.Contains(err.Error(), "submodule bin/sub") {
				t.Fatalf("expected the submodule's Git error, got %v", err)
			}
		})
	}
}

func TestBuildIncludesRuntimeBinaries(t *testing.T) {
	root := fixture(t)
	installer := []byte("#!/bin/sh\nexit 0\n")
	binary := []byte{'M', 'Z', 0, 255, 1}
	if err := os.MkdirAll(filepath.Join(root, "bin", "WiX"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "install"), installer, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "WiX", "dark.exe"), binary, 0644); err != nil {
		t.Fatal(err)
	}
	// A Windows checkout has no execute bits on disk. Only the index
	// distinguishes the installer from an ordinary binary.
	testGit(t, root, "init")
	testGit(t, root, "add", "-f", "--chmod=+x", "--", "bin/install")
	testGit(t, root, "add", "-f", "--chmod=-x", "--", "bin/WiX/dark.exe")
	bundle, err := Build(root, t.TempDir(), "version-fox/vfox-example", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	second, err := Build(root, t.TempDir(), "version-fox/vfox-example", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if bundle.SHA256 != second.SHA256 {
		t.Fatal("runtime binaries made the archive nondeterministic")
	}
	archive, err := zip.OpenReader(bundle.Archive)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	want := map[string][]byte{"bin/install": installer, "bin/WiX/dark.exe": binary}
	for _, file := range archive.File {
		expected, ok := want[file.Name]
		if !ok {
			continue
		}
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(r)
		closeErr := r.Close()
		if readErr != nil || closeErr != nil {
			t.Fatalf("read archive: %v, %v", readErr, closeErr)
		}
		if !bytes.Equal(data, expected) {
			t.Fatalf("runtime binary changed: %s", file.Name)
		}
		if file.Name == "bin/install" && file.Mode().Perm() != 0755 {
			t.Fatalf("installer lost its executable mode: %v", file.Mode())
		}
		if file.Name == "bin/WiX/dark.exe" && file.Mode().Perm() != 0644 {
			t.Fatalf("unexpected binary mode: %v", file.Mode())
		}
		delete(want, file.Name)
	}
	if len(want) != 0 {
		t.Fatalf("runtime helpers are missing from plugin archive: %v", want)
	}
}

func TestFollowSourceLinksRelativeTarget(t *testing.T) {
	root := fixture(t)
	dir := t.TempDir()
	deep := filepath.Join(dir, "nested")
	if err := os.Mkdir(deep, 0755); err != nil {
		t.Fatal(err)
	}
	direct := filepath.Join(dir, "direct")
	if err := os.Symlink(root, direct); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join("..", "direct"), filepath.Join(deep, "relative")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "parent")
	if err := os.Symlink(deep, link); err != nil {
		t.Fatal(err)
	}
	got, err := followSourceLinks(filepath.Join(link, "relative"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	// EvalSymlinks expands Windows short names. Compare directory identity.
	gotInfo, err := os.Stat(got)
	if err != nil {
		t.Fatal(err)
	}
	wantInfo, err := os.Stat(want)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(gotInfo, wantInfo) {
		t.Fatalf("resolved to %q, want %q", got, want)
	}
}

func TestSourceFSOpen(t *testing.T) {
	root := fixture(t)
	source := sourceFS(root)
	for _, name := range []string{".", "hooks/available.lua"} {
		t.Run(name, func(t *testing.T) {
			f, err := source.Open(name)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			got, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.Stat(filepath.Join(root, filepath.FromSlash(name)))
			if err != nil {
				t.Fatal(err)
			}
			if !os.SameFile(got, want) {
				t.Fatalf("wrong file for %q", name)
			}
		})
	}
	for _, name := range []string{"", "..", "../outside", "hooks/../metadata.lua", "/abs", "hooks//available.lua", "hooks/."} {
		if f, err := source.Open(name); !errors.Is(err, fs.ErrInvalid) {
			if f != nil {
				f.Close()
			}
			t.Errorf("Open(%q) = %v, want invalid path", name, err)
		}
	}
}

func TestFollowSourceLinksLimit(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	if err := os.Symlink(second, first); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(first, second); err != nil {
		t.Fatal(err)
	}
	if _, err := followSourceLinks(first); err == nil || !strings.Contains(err.Error(), "too many links") {
		t.Fatalf("expected a link limit error, got %v", err)
	}
}
