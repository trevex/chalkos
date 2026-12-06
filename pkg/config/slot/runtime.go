package slot

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// WriteRuntime writes the config for the node's services: the documents as
// runDir/config/<group>/<Kind>/<name>.json, readable by all, without Secrets and withheld kinds;
// replacing the directory removes what an earlier write left. Each granted unit's secret values go
// to runDir/credentials/<unit>/<secret>.<key>, readable by root alone, which the unit loads with
// LoadCredential=secret:<dir>. Every granted unit gets its directory, even empty, because systemd
// refuses to start a unit whose credential path is missing. A unit granted a withheld kind gets
// its documents whole as runDir/documents/<unit>/<Kind>.<name>.json, readable by root alone,
// which it loads with LoadCredential=document:<dir>.
func WriteRuntime(runDir string, docs []config.Document, schemas *schema.Schemas, units map[string][]string) error {
	creds, err := credentials(docs, schemas, units)
	if err != nil {
		return err
	}
	if err := replace(filepath.Join(runDir, "config"), func(tmp string) error {
		return writeDocuments(tmp, slices.DeleteFunc(slices.Clone(docs), func(d config.Document) bool {
			return schemas != nil && schemas.Withheld(d.APIVersion, d.Kind)
		}), false)
	}); err != nil {
		return err
	}
	root := filepath.Join(runDir, "credentials")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	for _, unit := range slices.Sorted(maps.Keys(creds)) {
		if err := syncFiles(filepath.Join(root, unit), creds[unit]); err != nil {
			return err
		}
	}
	withheld, err := withheldDocuments(docs, schemas, units)
	if err != nil {
		return err
	}
	if len(withheld) == 0 {
		return nil
	}
	root = filepath.Join(runDir, "documents")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	for _, unit := range slices.Sorted(maps.Keys(withheld)) {
		if err := syncFiles(filepath.Join(root, unit), withheld[unit]); err != nil {
			return err
		}
	}
	return nil
}

// withheldDocuments returns, by unit, the files of the documents of the withheld kinds it is
// granted, <Kind>.<name>.json each; a unit granted a withheld kind of which the config holds no
// document gets none, and a unit granted no withheld kind is left out.
func withheldDocuments(docs []config.Document, schemas *schema.Schemas, units map[string][]string) (map[string]map[string][]byte, error) {
	if schemas == nil {
		return nil, nil
	}
	withheld := map[string]bool{}
	for _, k := range schemas.Kinds() {
		withheld[k.Kind] = withheld[k.Kind] || k.Withheld
	}
	out := map[string]map[string][]byte{}
	for unit, kinds := range units {
		if !slices.ContainsFunc(kinds, func(k string) bool { return withheld[k] }) {
			continue
		}
		files := map[string][]byte{}
		for _, d := range docs {
			if !withheld[d.Kind] || !slices.Contains(kinds, d.Kind) {
				continue
			}
			data, err := json.Marshal(d.Object)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", d, err)
			}
			files[d.Kind+"."+d.Name+".json"] = append(data, '\n')
		}
		out[unit] = files
	}
	return out, nil
}

// ReadRuntime returns the documents WriteRuntime wrote below runDir/config, ordered by apiVersion,
// kind and name; none when there are none.
func ReadRuntime(runDir string) ([]config.Document, error) {
	root, err := filepath.EvalSymlinks(filepath.Join(runDir, "config"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return readDocuments(root)
}

// credentials returns, by unit, the files of the values its kinds' secretRefs name.
func credentials(docs []config.Document, schemas *schema.Schemas, units map[string][]string) (map[string]map[string][]byte, error) {
	secrets := config.Documents(docs).Secrets()
	out := map[string]map[string][]byte{}
	for unit, kinds := range units {
		if !validName(unit) {
			return nil, fmt.Errorf("the granted unit %q is no unit name", unit)
		}
		files := map[string][]byte{}
		for _, d := range docs {
			if d.IsSecret() || !slices.Contains(kinds, d.Kind) {
				continue
			}
			for _, r := range config.Refs(d, schemas) {
				ref, ok := r.Secret()
				if !ok {
					continue
				}
				if err := config.CheckCredential(ref); err != nil {
					return nil, fmt.Errorf("%s: %w", d, err)
				}
				v, ok := secrets.Lookup(ref)
				if !ok {
					return nil, fmt.Errorf("%s names key %q of Secret %q, which the config does not hold", d, ref.Key, ref.Name)
				}
				files[config.CredentialFile(ref)] = []byte(v)
			}
		}
		out[unit] = files
	}
	return out, nil
}

// syncFiles makes dir hold exactly files, each readable by root alone. A unit reads its
// credentials when it starts, after the restart that follows this, so files are replaced one by
// one rather than as a set.
func syncFiles(dir string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if _, keep := files[e.Name()]; !keep {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := atomicfile.Replace(filepath.Join(dir, name), files[name], 0o600); err != nil {
			return err
		}
	}
	return nil
}

// CredentialSecrets reads secret values from dir, a unit's $CREDENTIALS_DIRECTORY. A reference
// that could not name a credential file, such as one holding /, holds no value, so no reference
// reads a file outside dir.
func CredentialSecrets(dir string) func(config.SecretRef) (string, bool) {
	return func(ref config.SecretRef) (string, bool) {
		if dir == "" || config.CheckCredential(ref) != nil {
			return "", false
		}
		data, err := os.ReadFile(filepath.Join(dir, config.CredentialPrefix+"_"+config.CredentialFile(ref)))
		return string(data), err == nil
	}
}
