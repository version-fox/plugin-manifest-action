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
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func createJunction(t *testing.T, link, target string) {
	t.Helper()
	// Directory junctions can be created on NTFS without symlink privileges.
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, target)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create junction: %v: %s", err, output)
	}
	t.Cleanup(func() {
		// Remove only the junction, never recursively remove its target.
		if err := os.Remove(link); err != nil {
			t.Errorf("remove junction: %v", err)
		}
	})
}

func TestBuildThroughWindowsJunction(t *testing.T) {
	root := fixture(t)
	dir := t.TempDir()
	direct := filepath.Join(dir, "direct")
	createJunction(t, direct, root)
	t.Run("direct", func(t *testing.T) {
		assertSamePluginBundle(t, direct, root)
	})
	parent := filepath.Join(dir, "parent")
	createJunction(t, parent, filepath.Dir(root))
	t.Run("intermediate", func(t *testing.T) {
		assertSamePluginBundle(t, filepath.Join(parent, filepath.Base(root)), root)
	})
}

func TestBuildRejectsWindowsRuntimeJunction(t *testing.T) {
	root := fixture(t)
	link := filepath.Join(root, "lib", "linked")
	createJunction(t, link, t.TempDir())
	out := filepath.Join(t.TempDir(), "dist")
	if _, err := Build(root, out, "version-fox/vfox-example", ""); err == nil || !strings.Contains(err.Error(), "runtime file lib/linked must be a regular file") {
		t.Fatalf("expected runtime junction rejection, got %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("invalid source created output directory: %v", err)
	}
}

// A file-type symlink to a directory differs from a normal Go directory
// symlink, particularly when reached through a junction.
func createFileSymlink(t *testing.T, link, target string) {
	t.Helper()
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", link, target)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create file symlink: %v: %s", err, output)
	}
	t.Cleanup(func() {
		if err := os.Remove(link); err != nil {
			t.Errorf("remove symlink: %v", err)
		}
	})
}

func TestBuildThroughWindowsFileSymlink(t *testing.T) {
	root := fixture(t)
	dir := t.TempDir()
	deep := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(deep, 0755); err != nil {
		t.Fatal(err)
	}
	direct := filepath.Join(dir, "direct")
	createFileSymlink(t, direct, root)
	chain := filepath.Join(dir, "chain")
	createFileSymlink(t, chain, direct)
	rooted := filepath.Join(dir, "rooted")
	createFileSymlink(t, rooted, strings.TrimPrefix(direct, filepath.VolumeName(direct)))
	createFileSymlink(t, filepath.Join(deep, "relative"), `..\..\direct`)
	parent := filepath.Join(t.TempDir(), "parent")
	createJunction(t, parent, dir)
	shortcut := filepath.Join(dir, "shortcut")
	createJunction(t, shortcut, deep)
	for name, source := range map[string]string{
		"direct":                   direct,
		"chain":                    chain,
		"behind junction":          filepath.Join(parent, "direct"),
		"chain behind junction":    filepath.Join(parent, "chain"),
		"rooted behind junction":   filepath.Join(parent, "rooted"),
		"relative behind junction": filepath.Join(shortcut, "relative"),
	} {
		t.Run(name, func(t *testing.T) {
			assertSamePluginBundle(t, source, root)
		})
	}
}

func TestBuildReportsWindowsLinkLoop(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	createFileSymlink(t, first, second)
	createFileSymlink(t, second, first)
	out := filepath.Join(t.TempDir(), "dist")
	if _, err := Build(first, out, "version-fox/vfox-example", ""); err == nil {
		t.Fatal("expected a link loop to fail")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("link loop created output directory: %v", err)
	}
}

// TestBuildThroughWindowsMountPoint uses a temporary mount directory on the
// test volume; cleanup removes only the mount, never the volume contents.
func TestBuildThroughWindowsMountPoint(t *testing.T) {
	root := fixture(t)
	drive := filepath.VolumeName(root)
	if len(drive) != 2 || drive[1] != ':' {
		t.Skip("temporary directory is not on a drive letter")
	}
	volume, err := exec.Command("mountvol", drive+`\`, "/L").Output()
	if err != nil {
		t.Skipf("cannot inspect the test volume: %v", err)
	}
	mount, err := os.MkdirTemp("", "plugin-test-mount-")
	if err != nil {
		t.Fatal(err)
	}
	// Never recursively remove this directory: if mount cleanup fails, it
	// may still refer to the entire test volume.
	t.Cleanup(func() {
		if err := os.Remove(mount); err != nil {
			t.Errorf("remove empty mount directory: %v", err)
		}
	})
	cmd := exec.Command("mountvol", mount, strings.TrimSpace(string(volume)))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("mounting the test volume requires privileges: %s", output)
	}
	t.Cleanup(func() {
		if output, err := exec.Command("mountvol", mount, "/D").CombinedOutput(); err != nil {
			t.Errorf("remove mount point: %v: %s", err, output)
		}
	})
	source := filepath.Join(mount, strings.TrimPrefix(root, drive))
	resolved, err := followSourceLinks(source)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(strings.ToLower(resolved), `\\?\volume{`) {
		t.Fatalf("mount point was replaced by its volume name: %s", resolved)
	}
	assertSamePluginBundle(t, source, root)
}

// A volume GUID path can identify a subdirectory without being a mount root.
func TestBuildThroughWindowsVolumePathSymlink(t *testing.T) {
	root := fixture(t)
	drive := filepath.VolumeName(root)
	if len(drive) != 2 || drive[1] != ':' {
		t.Skip("temporary directory is not on a drive letter")
	}
	output, err := exec.Command("mountvol", drive+`\`, "/L").Output()
	if err != nil {
		t.Fatal(err)
	}
	target := strings.TrimSpace(string(output)) + strings.TrimPrefix(root, drive+`\`)
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	createFileSymlink(t, file, target)
	directory := filepath.Join(dir, "directory")
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/D", directory, target)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create directory symlink: %v: %s", err, output)
	}
	t.Cleanup(func() {
		if err := os.Remove(directory); err != nil {
			t.Errorf("remove symlink: %v", err)
		}
	})
	parent := filepath.Join(t.TempDir(), "parent")
	createJunction(t, parent, dir)
	for name, source := range map[string]string{
		"file": file, "directory": directory,
		"file behind junction":      filepath.Join(parent, "file"),
		"directory behind junction": filepath.Join(parent, "directory"),
	} {
		t.Run(name, func(t *testing.T) { assertSamePluginBundle(t, source, root) })
	}
}

func TestSourceFSRejectsWindowsPaths(t *testing.T) {
	source := sourceFS(fixture(t))
	for _, name := range []string{`..\outside`, `C:relative`, `C:\absolute`, `hooks\available.lua`, `\\server\share`, `\\?\C:\outside`, `C:/absolute`, "metadata.lua:stream"} {
		if f, err := source.Open(name); !errors.Is(err, fs.ErrInvalid) {
			if f != nil {
				f.Close()
			}
			t.Errorf("Open(%q) = %v, want invalid path", name, err)
		}
	}
}

// The Win32 extended path namespace allows a directory named aux on disk.
func TestBuildKeepsReservedDirectoryName(t *testing.T) {
	root := fixture(t)
	dir := `\\?\` + filepath.Join(root, "lib") + `\aux`
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	const contents = "return {}\n"
	if err := os.WriteFile(dir+`\a.lua`, []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}
	assertPluginArchiveMember(t, root, "lib/aux/a.lua", contents)
}
