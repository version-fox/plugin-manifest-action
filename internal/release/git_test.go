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
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func testGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := git(root, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func gitFixture(t *testing.T) (string, string, string) {
	t.Helper()
	root := fixture(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	testGit(t, root, "init", "-b", "main")
	// Keep the fixture's LF bytes stable across checkouts.
	testGit(t, root, "config", "core.autocrlf", "false")
	testGit(t, root, "config", "user.name", "Test")
	testGit(t, root, "config", "user.email", "test@example.com")
	testGit(t, root, "add", ".")
	testGit(t, root, "commit", "-m", "Initial plugin")
	testGit(t, root, "init", "--bare", remote)
	testGit(t, root, "remote", "add", "origin", remote)
	testGit(t, root, "push", "origin", "main")
	return root, remote, testGit(t, root, "rev-parse", "HEAD")
}

func TestReleaseRetryUsesSameCommit(t *testing.T) {
	root, _, source := gitFixture(t)
	testReleaseRetry(t, root, source)
}

func TestReleaseRetryWithCRLFCheckout(t *testing.T) {
	_, remote, source := gitFixture(t)
	root := t.TempDir()
	testGit(t, root, "clone", "-c", "core.autocrlf=true", "-b", "main", remote, ".")
	data, err := os.ReadFile(filepath.Join(root, "metadata.lua"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("\r\n")) {
		t.Fatal("expected CRLF in the checkout")
	}
	testReleaseRetry(t, root, source)
}

func testReleaseRetry(t *testing.T, root, source string) {
	t.Helper()
	req := Request{Root: root, Version: "1.0.1", SourceSHA: source, Branch: "main", Event: "workflow_dispatch", Ref: "refs/heads/main"}
	first, err := Prepare(req)
	if err != nil {
		t.Fatal(err)
	}
	before, err := Build(root, t.TempDir(), "owner/example", first.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Push(); err != nil {
		t.Fatal(err)
	}
	testGit(t, root, "checkout", "--detach", source)
	second, err := Prepare(req)
	if err != nil {
		t.Fatal(err)
	}
	if second.NeedsPush || first.Commit != second.Commit {
		t.Fatalf("retry changed release commit: %#v %#v", first, second)
	}
	after, err := Build(root, t.TempDir(), "owner/example", second.Version)
	if err != nil {
		t.Fatal(err)
	}
	if before.SHA256 != after.SHA256 {
		t.Fatal("retry changed release artifact")
	}
}

func TestRejectReusingVersionForDifferentSource(t *testing.T) {
	root, _, source := gitFixture(t)
	req := Request{Root: root, Version: "1.0.1", SourceSHA: source, Branch: "main", Event: "workflow_dispatch", Ref: "refs/heads/main"}
	snapshot, err := Prepare(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := snapshot.Push(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "lib/new.lua"), []byte("return {}"), 0644); err != nil {
		t.Fatal(err)
	}
	testGit(t, root, "add", ".")
	testGit(t, root, "commit", "-m", "More code")
	testGit(t, root, "push", "origin", "HEAD:main")
	req.SourceSHA = testGit(t, root, "rev-parse", "HEAD")
	if _, err := Prepare(req); err == nil {
		t.Fatal("existing version accepted different source")
	}
}

func TestTagReleaseRequiresMatchingMetadata(t *testing.T) {
	root, _, source := gitFixture(t)
	testGit(t, root, "tag", "v1.0.1")
	_, err := Prepare(Request{Root: root, SourceSHA: source, Event: "push", Ref: "refs/tags/v1.0.1"})
	if err == nil {
		t.Fatal("mismatching metadata/tag accepted")
	}
}

func TestRejectManualReleaseFromFeatureBranch(t *testing.T) {
	root, _, source := gitFixture(t)
	_, err := Prepare(Request{Root: root, Version: "1.0.1", SourceSHA: source, Branch: "main", Event: "workflow_dispatch", Ref: "refs/heads/feature"})
	if err == nil {
		t.Fatal("non-default-branch manual release accepted")
	}
}

func TestAtomicPushRejectsAdvancedBranchWithoutTag(t *testing.T) {
	root, remote, source := gitFixture(t)
	snapshot, err := Prepare(Request{Root: root, Version: "1.0.1", SourceSHA: source, Branch: "main", Event: "workflow_dispatch", Ref: "refs/heads/main"})
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	testGit(t, root, "clone", "--branch", "main", remote, other)
	testGit(t, other, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "Concurrent update")
	testGit(t, other, "push", "origin", "main")
	if err := snapshot.Push(); err == nil {
		t.Fatal("concurrent branch update was overwritten")
	}
	if tag := testGit(t, root, "ls-remote", "origin", "refs/tags/v1.0.1"); tag != "" {
		t.Fatal("failed atomic push still published the tag")
	}
}

// stageSymlink records a symlink in the index and leaves the file that Git writes
// for it when core.symlinks is false. name is relative to the repository root.
func stageSymlink(t *testing.T, repo, name, target string) {
	t.Helper()
	path := filepath.Join(repo, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(target), 0644); err != nil {
		t.Fatal(err)
	}
	testGit(t, repo, "config", "core.symlinks", "false")
	blob := testGit(t, repo, "hash-object", "-w", "--no-filters", "--", name)
	testGit(t, repo, "update-index", "--add", "--cacheinfo", "120000,"+blob+","+name)
}

func requireSymlinkError(t *testing.T, root, name string) {
	t.Helper()
	_, err := Build(root, t.TempDir(), "owner/example", "")
	if err == nil || !strings.Contains(err.Error(), strconv.Quote(name)+" is a symlink") {
		t.Fatalf("expected committed symlink %q to be rejected, got %v", name, err)
	}
}

func TestBuildRejectsCommittedSymlinks(t *testing.T) {
	names := []string{"metadata.lua", "LICENSE", "LICENSE.md", "LICENSE.txt", "hooks/data.txt", "lib/data.json", "bin/tool", "bin"}
	if runtime.GOOS != "windows" {
		names = append(names, "lib/tab\tand\nnewline ")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			root, _, _ := gitFixture(t)
			stageSymlink(t, root, name, "../shared/target")
			testGit(t, root, "commit", "-m", "Add symlink")
			if status := testGit(t, root, "status", "--porcelain"); status != "" {
				t.Fatalf("checkout is not clean: %s", status)
			}
			requireSymlinkError(t, root, name)
		})
	}
}

func TestBuildIgnoresSymlinksOutsidePackage(t *testing.T) {
	root, _, _ := gitFixture(t)
	for _, name := range []string{"README.md", "docs/guide.md", "library/data.json", "hooks.txt"} {
		stageSymlink(t, root, name, "../shared/target")
	}
	if _, err := Build(root, t.TempDir(), "owner/example", ""); err != nil {
		t.Fatal(err)
	}
}

func TestBuildChecksOnlyItsOwnSubdirectory(t *testing.T) {
	repo := t.TempDir()
	plugin := filepath.Join(repo, "plugins", "example")
	if err := os.CopyFS(plugin, os.DirFS(fixture(t))); err != nil {
		t.Fatal(err)
	}
	testGit(t, repo, "init", "-b", "main")
	testGit(t, repo, "add", ".")
	stageSymlink(t, repo, "lib/data.json", "../shared/target")
	stageSymlink(t, repo, "plugins/other/lib/data.json", "../shared/target")
	if _, err := Build(plugin, t.TempDir(), "owner/example", ""); err != nil {
		t.Fatal(err)
	}
	stageSymlink(t, repo, "plugins/example/lib/data.json", "../shared/target")
	requireSymlinkError(t, plugin, "lib/data.json")
}

func TestBuildRejectsCommittedSymlinkInWorktree(t *testing.T) {
	root, _, _ := gitFixture(t)
	stageSymlink(t, root, "lib/link.json", "data.json")
	testGit(t, root, "commit", "-m", "Add symlink")
	worktree := filepath.Join(t.TempDir(), "worktree")
	testGit(t, root, "worktree", "add", "--detach", worktree)
	info, err := os.Lstat(filepath.Join(worktree, "lib/link.json"))
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("expected Git to write an ordinary file, got %v, %v", info, err)
	}
	requireSymlinkError(t, worktree, "lib/link.json")
}

func TestBuildReportsUnreadableRepository(t *testing.T) {
	root := fixture(t)
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: missing\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := Build(root, t.TempDir(), "owner/example", "")
	if err == nil || !strings.Contains(err.Error(), "read Git index") {
		t.Fatalf("expected an unreadable repository to fail, got %v", err)
	}
}

func TestBuildWithoutGit(t *testing.T) {
	t.Setenv("PATH", "")
	if _, err := Build(fixture(t), t.TempDir(), "owner/example", ""); err != nil {
		t.Fatal(err)
	}
}

// Git does not search every parent, for example not across a mount point. A ceiling
// stops it in the same way without needing a mount.
func TestBuildIgnoresRepositoryBeyondGitDiscovery(t *testing.T) {
	parent := t.TempDir()
	source := filepath.Join(parent, "source")
	if err := os.CopyFS(source, os.DirFS(fixture(t))); err != nil {
		t.Fatal(err)
	}
	testGit(t, parent, "init", "-b", "main")
	stageSymlink(t, parent, "source/lib/data.json", "../shared/target")
	t.Setenv("GIT_CEILING_DIRECTORIES", parent)
	if _, err := Build(source, t.TempDir(), "owner/example", ""); err != nil {
		t.Fatal(err)
	}
}

func TestBuildReportsEmptyGitDirectory(t *testing.T) {
	root := fixture(t)
	if err := os.Mkdir(filepath.Join(root, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(root))
	_, err := Build(root, t.TempDir(), "owner/example", "")
	if err == nil || !strings.Contains(err.Error(), "read Git index") {
		t.Fatalf("expected a damaged repository to fail, got %v", err)
	}
}

func TestBuildRequiresGitForCheckout(t *testing.T) {
	root, _, _ := gitFixture(t)
	t.Setenv("PATH", "")
	_, err := Build(root, t.TempDir(), "owner/example", "")
	if err == nil || !strings.Contains(err.Error(), "read Git index") {
		t.Fatalf("expected a checkout without Git installed to fail, got %v", err)
	}
}
