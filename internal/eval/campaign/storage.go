package campaign

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func (r Run) path(index int) string { return filepath.Join(r.Dir, fmt.Sprintf("%06d", index+1)) }

func (r Run) open(resume bool) error {
	if r.Fingerprint == "" || len(r.Plans) == 0 {
		return errors.New("campaign needs a fingerprint and planned trials")
	}
	for _, p := range r.Plans {
		if len(p.Jobs) == 0 || p.Trial.Pipeline == retiredGeneralist {
			return errors.New("cannot execute an archived pipeline")
		}
	}
	path := filepath.Join(r.Dir, "manifest.json")
	if resume {
		if err := private(r.Dir); err != nil {
			return err
		}
		data, err := read(path)
		if err != nil {
			return fmt.Errorf("read campaign manifest: %w", err)
		}
		var key string
		if json.Unmarshal(data, &key) != nil || key != r.Fingerprint+"/"+r.Policy {
			return errors.New("campaign configuration, controller policy or corpus changed")
		}
		return nil
	}
	if err := os.Mkdir(r.Dir, 0700); err != nil {
		return fmt.Errorf("create new campaign directory: %w", err)
	}
	if err := write(path, r.Fingerprint+"/"+r.Policy); err != nil {
		return err
	}
	return syncDir(r.Dir)
}

func private(dir string) error {
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("expected private campaign directory")
	}
	return nil
}

func syncDir(path string) error {
	dir, err := os.Open(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("open directory: %w", err)
	}
	return errors.Join(dir.Sync(), dir.Close())
}

const privateFile = 0600

func write(path string, v any) (err error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("open campaign directory: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	f, err := root.OpenFile(filepath.Base(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, privateFile)
	if err != nil {
		return fmt.Errorf("reserve record: %w", err)
	}
	return errors.Join(json.NewEncoder(f).Encode(v), f.Sync(), f.Close())
}

func (r Run) checksum(i int, data []byte) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s/%d/", r.Fingerprint, i)
	h.Write(data)
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (r Run) save(i int, record Record) error {
	dir := r.path(i)
	path := filepath.Join(dir, "result.json")
	if err := write(path, record); err != nil {
		return err
	}
	data, err := read(path)
	if err != nil {
		return fmt.Errorf("read result: %w", err)
	}
	if sealErr := write(filepath.Join(dir, "seal.json"), r.checksum(i, data)); sealErr != nil {
		return sealErr
	}
	return syncDir(dir)
}

// Read checks the campaign, index and stored bytes before returning a trial.
func (r Run) Read(i int) (Record, error) {
	var rec Record
	dir := r.path(i)
	if err := private(dir); err != nil {
		return rec, err
	}
	data, err := read(filepath.Join(dir, "result.json"))
	if err != nil {
		return rec, fmt.Errorf("read result: %w", err)
	}
	seal, err := read(filepath.Join(dir, "seal.json"))
	var key string
	if err != nil || json.Unmarshal(seal, &key) != nil || key != r.checksum(i, data) {
		return rec, errors.New("incomplete or modified trial")
	}
	//nolint:musttag // The case and trial interchange uses the exported field names verbatim.
	if decodeErr := json.NewDecoder(bytes.NewReader(data)).Decode(&rec); decodeErr != nil {
		return rec, fmt.Errorf("decode trial: %w", decodeErr)
	}
	return rec, nil
}

func read(path string) (b []byte, err error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("open campaign directory: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	data, err := root.ReadFile(filepath.Base(path))
	if err != nil {
		return nil, fmt.Errorf("read campaign file: %w", err)
	}
	return data, nil
}
