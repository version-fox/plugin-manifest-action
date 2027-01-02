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
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Verify the member name and bytes, not just that the build succeeds.
func assertPluginArchiveMember(t *testing.T, root, name, contents string) {
	t.Helper()
	bundle, err := Build(root, t.TempDir(), "version-fox/vfox-example", "")
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(bundle.Archive)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for _, file := range archive.File {
		if file.Name != name {
			continue
		}
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != contents {
			t.Fatalf("member %q: got %q, want %q", name, data, contents)
		}
		return
	}
	t.Fatalf("missing archive member %q", name)
}

func TestBuildKeepsNonUTF8DirectoryName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses UTF-16 paths")
	}
	root := fixture(t)
	dir := filepath.Join(root, "lib", "caf\xe9")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Skipf("filesystem refuses this non-UTF-8 name: %v", err)
	}
	const contents = "return {}\n"
	if err := os.WriteFile(filepath.Join(dir, "a.lua"), []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}
	assertPluginArchiveMember(t, root, "lib/caf\xe9/a.lua", contents)
}

// Backslashes and colons are ordinary characters in names outside Windows.
func TestBuildKeepsBackslashAndColonNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not allow these names")
	}
	root := fixture(t)
	dir := filepath.Join(root, "lib", `a\b:c`)
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	const contents = "return {}\n"
	if err := os.WriteFile(filepath.Join(dir, "a.lua"), []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}
	assertPluginArchiveMember(t, root, `lib/a\b:c/a.lua`, contents)
}

func TestSourceFSRejectsNULByte(t *testing.T) {
	source := sourceFS(fixture(t))
	if f, err := source.Open("lib/invalid\x00name"); !errors.Is(err, fs.ErrInvalid) {
		if f != nil {
			f.Close()
		}
		t.Errorf("Open with NUL byte = %v, want invalid path", err)
	}
}
