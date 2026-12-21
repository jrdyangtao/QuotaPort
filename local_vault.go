package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// The application keeps the wrapping key and ciphertext on this Mac, outside
// the signed .app. Anyone who can read both can recover the credentials.
type localVault struct{ dir string }

func newLocalVault(dir string) *localVault {
	return &localVault{dir: filepath.Join(dir, "Credentials")}
}

var errPrivate = errors.New("invalid local credential file or permissions")

func (v *localVault) path(site string) string {
	return filepath.Join(v.dir, fmt.Sprintf("%x.bin", sha256.Sum256([]byte(site))))
}

func privateOwner(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid() && info.Mode().Perm()&0077 == 0
}

func (v *localVault) checkDirectory(create bool) error {
	if create {
		if err := os.MkdirAll(v.dir, 0700); err != nil {
			return err
		}
	}
	info, err := os.Lstat(v.dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || !privateOwner(info) {
		return errPrivate
	}
	return nil
}

func readPrivate(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !privateOwner(info) || info.Size() > 32<<10 {
		return nil, errPrivate
	}
	return io.ReadAll(io.LimitReader(f, 32<<10))
}

// Write into a private temporary file first. The installation key is published
// only if absent, so another launch cannot accidentally replace it.
func (v *localVault) write(path string, data []byte, createOnly bool) error {
	f, err := os.CreateTemp(v.dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if createOnly {
		return os.Link(f.Name(), path)
	}
	return os.Rename(f.Name(), path)
}

func (v *localVault) box(create bool) (cipher.AEAD, error) {
	path := filepath.Join(v.dir, "local.key")
	key, err := readPrivate(path)
	if create && errors.Is(err, os.ErrNotExist) {
		fresh := make([]byte, 32)
		rand.Read(fresh)
		err = v.write(path, fresh, true)
		clear(fresh)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		key, err = readPrivate(path)
	}
	if err != nil {
		return nil, err
	}
	defer clear(key)
	if len(key) != 32 {
		return nil, errPrivate
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (v *localVault) Read(site string) (string, error) {
	if err := v.checkDirectory(false); err != nil {
		return "", err
	}
	data, err := readPrivate(v.path(site))
	if err != nil {
		return "", err
	}
	box, err := v.box(false)
	if err != nil {
		return "", err
	}
	plain, err := box.Open(nil, nil, data, []byte(site))
	if err != nil {
		return "", err
	}
	defer clear(plain)
	return string(plain), nil
}

func (v *localVault) Store(site, key string) error {
	if site == "" || len(key) == 0 || len(key) > 16384 {
		return errPrivate
	}
	if err := v.checkDirectory(true); err != nil {
		return err
	}
	box, err := v.box(true)
	if err != nil {
		return err
	}
	return v.write(v.path(site), box.Seal(nil, nil, []byte(key), []byte(site)), false)
}

func (v *localVault) Delete(site string) error {
	err := v.checkDirectory(false)
	if err == nil {
		err = os.Remove(v.path(site))
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
