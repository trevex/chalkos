// Package flavor names the flavor an image carries beside what every image has. The flavor's module
// writes its name to File; a plain image has no File.
package flavor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// File names the image's flavor: the name and a line break.
const File = "/etc/chalkos/flavor"

// None is the flavor of a plain image, which has no File.
const None = ""

// Read returns the flavor the file at path names; None when the file is missing.
func Read(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return None, nil
	}
	if err != nil {
		return "", err
	}
	name := strings.TrimSuffix(string(data), "\n")
	if name == "" || strings.ContainsAny(name, "\n/ ") {
		return "", fmt.Errorf("%s names no flavor: %q", path, data)
	}
	return name, nil
}
