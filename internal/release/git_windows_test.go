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
	"testing"
)

func TestBuildUnpackedPluginThroughJunction(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "sub", "plugin"), os.DirFS(helperFixture(t, 0755))); err != nil {
		t.Fatal(err)
	}
	// Keep the junction in a parent component so WalkDir sees a directory at its root.
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", "junction", "sub")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	link := filepath.Join(dir, "junction")
	t.Cleanup(func() {
		if err := os.Remove(link); err != nil {
			t.Error(err)
		}
	})
	checkDiskMode(t, filepath.Join(link, "plugin"))
}
