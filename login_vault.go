package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Dedicated key and namespace. No Keychain lookup, migration, or fallback.
// localVault.box uses a random 256-bit key and prepends a new random GCM
// nonce on every Seal. The site scope includes the UUID and canonical root.
type loginVault struct{ localVault }

func newLoginVault(dir string) *loginVault {
	return &loginVault{localVault{filepath.Join(dir, "Sub2Logins")}}
}

const loginVersion = "QP-sub2-login/1:"

func (v *loginVault) lock(create bool) (*os.File, error) {
	parent := filepath.Dir(v.dir)
	if real, e := filepath.EvalSymlinks(parent); e != nil || real != parent {
		return nil, errPrivate
	}
	if err := v.checkDirectory(create); err != nil {
		return nil, err
	}
	real, e := filepath.EvalSymlinks(v.dir)
	if e != nil || real != v.dir {
		return nil, errPrivate
	}
	f, e := os.OpenFile(v.dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if e != nil {
		return nil, e
	}
	s, e := f.Stat()
	if e != nil || !privateOwner(s) || s.Mode().Perm() != 0700 || syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errPrivate
	}
	return f, nil
}
func loginFile(path string) error {
	s, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !s.Mode().IsRegular() || !privateOwner(s) || s.Mode().Perm() != 0600 || s.Sys().(*syscall.Stat_t).Nlink != 1 {
		return errPrivate
	}
	return nil
}
func (v *loginVault) keyOK(create bool) error {
	e := loginFile(filepath.Join(v.dir, "local.key"))
	if create && os.IsNotExist(e) {
		files, err := os.ReadDir(v.dir)
		if err != nil || len(files) != 0 {
			return errPrivate
		}
		return nil
	}
	if e != nil {
		return errPrivate
	}
	return nil
}
func (v *loginVault) read(scope string) (siteLogin, error) {
	var pair [2]string
	if scope == "" || v.keyOK(false) != nil {
		return siteLogin{}, errPrivate
	}
	path := v.path(scope)
	if loginFile(path) != nil {
		return siteLogin{}, errPrivate
	}
	raw, e := readPrivate(path)
	if e != nil || len(raw) < 29 || raw[0] != 1 {
		return siteLogin{}, errPrivate
	}
	box, e := v.box(false)
	if e != nil {
		return siteLogin{}, errPrivate
	}
	plain, e := box.Open(nil, nil, raw[1:], []byte(loginVersion+scope))
	if e != nil {
		return siteLogin{}, errPrivate
	}
	defer clear(plain)
	if json.Unmarshal(plain, &pair) != nil {
		return siteLogin{}, errPrivate
	}
	l := siteLogin{pair[0], pair[1]}
	if !l.valid() {
		return siteLogin{}, errPrivate
	}
	return l, nil
}
func (v *loginVault) load(scope string) (siteLogin, error) {
	f, e := v.lock(false)
	if e != nil {
		return siteLogin{}, e
	}
	defer f.Close()
	if e = loginFile(v.path(scope)); e != nil {
		return siteLogin{}, e
	}
	return v.read(scope)
}
func (v *loginVault) account(scope string) (string, error) {
	l, e := v.load(scope)
	if errors.Is(e, os.ErrNotExist) {
		return "", nil
	}
	return l.email, e
}
func (v *loginVault) save(scope string, l siteLogin) error {
	if scope == "" || !l.valid() {
		return errPrivate
	}
	f, e := v.lock(true)
	if e != nil {
		return e
	}
	defer f.Close()
	path := v.path(scope)
	e = loginFile(path)
	fresh := os.IsNotExist(e)
	if !fresh {
		if e != nil {
			return e
		}
		if _, e = v.read(scope); e != nil {
			return e
		}
	}
	if v.keyOK(true) != nil {
		return errPrivate
	}
	box, e := v.box(true)
	if e != nil {
		return e
	}
	raw, e := json.Marshal([2]string{l.email, l.password})
	if e != nil {
		return e
	}
	defer clear(raw)
	return v.write(path, box.Seal([]byte{1}, nil, raw, []byte(loginVersion+scope)), fresh)
}
func (v *loginVault) remove(scope string) error {
	if scope == "" {
		return errPrivate
	}
	f, e := v.lock(false)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	defer f.Close()
	path := v.path(scope)
	if e = loginFile(path); os.IsNotExist(e) {
		return nil
	} else if e != nil {
		return e
	}
	return os.Remove(path)
}
