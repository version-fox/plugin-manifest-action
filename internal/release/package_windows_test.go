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
