package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

const (
	headURL      = "https://api.github.com/repos/xqy2006/ModelTrace/git/ref/heads/main"
	dataOrigin   = "https://raw.githubusercontent.com/xqy2006/ModelTrace/"
	pluginAssets = "/codex-plugin/modeltrace-guard/assets/"
	maxBankSize  = 5 << 20
)

var (
	commitHex  = regexp.MustCompile(`^[a-f0-9]{40}$`)
	digestHex  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	errLibrary = errors.New("指纹库操作未完成：请检查网络、来源、完整性、版本兼容性或目录权限；原库未变")
)

func checksum(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

type revision struct {
	Commit, Digest, Built string
	Data                  []byte
}
type nativeLibrary struct {
	Current, Previous *revision
	Behavioral        []byte
	active            *bankCatalog
	styles            []styleReference
}

func (l nativeLibrary) current() *bankCatalog {
	if l.active != nil {
		return l.active
	}
	c, _ := catalog()
	return c
}
func (rev *revision) version() string {
	if rev == nil {
		return bankVersion
	}
	return "ModelTrace v6 · " + rev.Built + " · " + rev.Commit[:10]
}
func (l nativeLibrary) status() Fields {
	source := "内置 · c7faf6b1e152a28a06702c094ec2b6bcf1de0fc0"
	if l.Current != nil {
		source = "GitHub · " + l.Current.Commit
	}
	status := Fields{"source": source, "behavior": len(l.styles), "styleVersion": styleVersion, "rollback": l.Current != nil, "previous": l.Previous.version()}
	if c := l.current(); c != nil {
		status["digest"] = c.Digest
		status["built"] = c.Built
	}
	return status
}

// Require the complete local scorer ABI, not just a matching schema string.
// Bound dimensions before JavaScriptCore gets a chance to allocate tensors.
func sameShape(key string, a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			if !sameShape(k, v, y[k]) {
				return false
			}
		}
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i, v := range x {
			if !sameShape(key, v, y[i]) {
				return false
			}
		}
	case float64:
		n, ok := b.(float64)
		if !ok || math.Abs(n) > 1e9 {
			return false
		}
		switch key {
		case "M", "shape", "bits", "r", "n_lm", "a", "b", "rc":
			return x == n
		}
	case string:
		y, ok := b.(string)
		if !ok {
			return false
		}
		switch key {
		case "schema":
			return x == y
		case "present_sources":
			return y != "" && safeSlug(y) == y
		}
		if len(y) != len(x) {
			return false
		}
		raw, err := base64.StdEncoding.Strict().DecodeString(y)
		return err == nil && len(raw) == lenDecoded(x)
	default:
		return false
	}
	return true
}
func lenDecoded(s string) int { b, _ := base64.StdEncoding.DecodeString(s); return len(b) }
func (rev *revision) validate() (*bankCatalog, error) {
	builtin, e := catalog()
	if e != nil || rev == nil {
		return builtin, e
	}
	if !commitHex.MatchString(rev.Commit) || len(rev.Data) > maxBankSize || checksum(rev.Data) != rev.Digest || !uniqueJSON(rev.Data) {
		return nil, errLibrary
	}
	created, e := time.Parse(time.RFC3339Nano, rev.Built)
	base, _ := time.Parse(time.RFC3339Nano, builtin.Built)
	if e != nil || !created.After(base) {
		return nil, errLibrary
	}
	c, e := parseCatalog(string(rev.Data), rev.version(), rev.Digest)
	if e != nil || c.Built != rev.Built {
		return nil, errLibrary
	}
	type details struct {
		Portable any `json:"v6_portable"`
		Models   []struct {
			Counts []int
			Valid  int `json:"valid_number_count"`
		}
		Queries int `json:"recommended_queries"`
		Minimum int `json:"minimum_valid_numbers"`
		Method  struct {
			Range []int
			Alpha float64
			Name  string
		}
	}
	var src, next details
	if json.Unmarshal([]byte(bankJSON), &src) != nil || json.Unmarshal(rev.Data, &next) != nil || next.Queries != 3 || next.Minimum != 80 || next.Method.Name != src.Method.Name || next.Method.Alpha != src.Method.Alpha || len(next.Method.Range) != 2 || next.Method.Range[0] != 1 || next.Method.Range[1] != 355 || !sameShape("", src.Portable, next.Portable) {
		return nil, errLibrary
	}
	for _, m := range next.Models {
		sum := 0
		for _, n := range m.Counts {
			if n < 0 || n > 1e8 {
				return nil, errLibrary
			}
			sum += n
		}
		if len(m.Counts) != 355 || sum != m.Valid || sum < 80 {
			return nil, errLibrary
		}
	}
	// Synthetic negative control, never sent to any endpoint.
	var test [][]int
	for j, q := range c.Questions {
		v := make([]int, q.Count)
		for i := range v {
			v[i] = 1 + (i*i+31*j+17*i)%355
		}
		test = append(test, v)
	}
	scores, e := scoreCatalog(c, test)
	if e != nil || scores[0].Accepted != "" {
		return nil, errLibrary
	}
	return c, nil
}
func (l *nativeLibrary) validate() error {
	var e error
	if l.active, e = l.Current.validate(); e != nil {
		return e
	}
	if l.Previous != nil {
		if l.Current == nil {
			return errLibrary
		}
		if _, e = l.Previous.validate(); e != nil {
			return e
		}
	}
	l.styles = nil
	if len(l.Behavioral) > 0 {
		l.styles, e = parseStyles(l.Behavioral)
	}
	return e
}
func readLibraryData(path string, limit int64, private bool) ([]byte, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() > limit || private && !privateOwner(st) {
		return nil, errLibrary
	}
	raw, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || int64(len(raw)) > limit {
		return nil, errLibrary
	}
	return raw, nil
}
func (b *modelBook) libraryPath() string {
	return filepath.Join(filepath.Dir(b.path), "native-library-v1.json")
}
func (b *modelBook) loadLibrary() {
	v := localVault{dir: filepath.Dir(b.path)}
	if e := v.checkDirectory(false); os.IsNotExist(e) {
		return
	} else if e != nil {
		b.libraryMessage = "指纹库目录异常，已使用内置库"
		return
	}
	raw, e := readLibraryData(b.libraryPath(), 16<<20, true)
	if os.IsNotExist(e) {
		return
	}
	var l nativeLibrary
	if e != nil || json.Unmarshal(raw, &l) != nil || l.validate() != nil {
		b.libraryMessage = "本地更新或行为库校验失败，已使用内置库"
		return
	}
	b.library = l
}

// The HTTP worker accepts no request configuration or probe state. Fetch the
// real upstream plugin provenance at one immutable revision; never fetch JS.
func fetchRevision(ctx context.Context, client *http.Client, current *bankCatalog) (*revision, error) {
	get := func(url string, limit int64) ([]byte, error) {
		req, e := http.NewRequestWithContext(ctx, "GET", url, nil)
		if e != nil {
			return nil, errLibrary
		}
		res, e := client.Do(req)
		if e != nil {
			return nil, errLibrary
		}
		defer res.Body.Close()
		if res.StatusCode != 200 || res.ContentLength > limit || res.Header.Get("Content-Encoding") != "" {
			return nil, errLibrary
		}
		raw, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if e != nil || int64(len(raw)) > limit {
			return nil, errLibrary
		}
		return raw, nil
	}
	var head struct {
		Ref    string
		Object struct{ Type, SHA string }
	}
	raw, e := get(headURL, 32<<10)
	if e != nil || !uniqueJSON(raw) || json.Unmarshal(raw, &head) != nil || head.Ref != "refs/heads/main" || head.Object.Type != "commit" || !commitHex.MatchString(head.Object.SHA) {
		return nil, errors.New("ModelTrace · 无法核验 GitHub 提交；请检查网络与接口限流，原库未变")
	}
	root := dataOrigin + head.Object.SHA + pluginAssets
	var meta struct {
		BankPath, BankSHA256, ScorerSHA256, BankBuiltAt string
		ModelCount                                      int
	}
	raw, e = get(root+"provenance.json", 32<<10)
	if e != nil || !uniqueJSON(raw) || json.Unmarshal(raw, &meta) != nil || meta.BankPath != "data/unified_bank.json" || meta.ScorerSHA256 != scorerDigest || meta.ModelCount != 23 || !digestHex.MatchString(meta.BankSHA256) || current == nil {
		return nil, errors.New("ModelTrace · 来源清单或评分器版本不兼容，原库未变")
	}
	if meta.BankSHA256 == current.Digest && meta.BankBuiltAt == current.Built {
		return nil, nil
	}
	t, e := time.Parse(time.RFC3339Nano, meta.BankBuiltAt)
	prior, _ := time.Parse(time.RFC3339Nano, current.Built)
	if e != nil || !t.After(prior) || t.After(time.Now().Add(24*time.Hour)) {
		return nil, errors.New("ModelTrace · 构建时间异常或版本未更新，原库未变")
	}
	raw, e = get(root+"unified_bank.json", maxBankSize)
	if e != nil || checksum(raw) != meta.BankSHA256 {
		return nil, errors.New("ModelTrace · 统计库下载或 SHA-256 校验失败，原库未变")
	}
	return &revision{head.Object.SHA, meta.BankSHA256, meta.BankBuiltAt, raw}, nil
}
func changeLibrary(ctx context.Context, action, path, file string, l nativeLibrary, client *http.Client) probeEvent {
	fail := probeEvent{err: errLibrary}
	msg := "指纹库已更新，历史记录不重算"
	switch action {
	case "bankUpdate":
		next, e := fetchRevision(ctx, client, l.current())
		if e != nil {
			return probeEvent{err: e}
		}
		if next == nil {
			return probeEvent{message: "已是当前上游版本，未更改"}
		}
		l.Previous, l.Current = l.Current, next
	case "bankRollback":
		if l.Current == nil {
			return fail
		}
		l.Current, l.Previous = l.Previous, nil
		msg = "已回退至 " + l.Current.version()
	case "bankImport":
		if filepath.Base(file) != "bank.generated.json" {
			return probeEvent{err: errors.New("行为库 · 文件名不匹配，请选择原始 bank.generated.json")}
		}
		raw, e := readLibraryData(file, 2<<20, false)
		if e != nil {
			return probeEvent{err: errors.New("行为库 · 无法读取，请检查权限、链接和 2 MiB 限制")}
		}
		l.Behavioral, e = extractStyles(raw)
		if e != nil {
			return probeEvent{err: errors.New("行为库 · SHA-256 或行为数据校验不符，请核对原始提交与文件版本")}
		}
		msg = "已导入 " + styleVersion + "，仅保留行为基线"
	case "bankRemove":
		l.Behavioral = nil
		msg = "已移除本地行为库"
	default:
		return fail
	}
	if ctx.Err() != nil || l.validate() != nil {
		return probeEvent{err: errors.New("指纹库兼容性或离线自检未通过，原库未变")}
	}
	v := localVault{dir: filepath.Dir(path)}
	buf, e := json.Marshal(l)
	if e != nil || len(buf) > 16<<20 || v.checkDirectory(true) != nil || ctx.Err() != nil || v.write(path, buf, false) != nil {
		return probeEvent{err: errors.New("指纹库写入失败，请检查私有目录权限与可用空间")}
	}
	return probeEvent{library: &l, message: msg}
}
func (b *modelBook) manageLibrary(action string, p probeInput) {
	if !p.Confirm || b.cancel != nil || recoveryStore(b.path).pending() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	b.cancel = cancel
	b.step = 0
	b.area = "library"
	b.message = ""
	b.libraryMessage = "正在核验只读指纹数据…"
	l, path, file := b.library, b.libraryPath(), p.importPath
	go func() {
		defer cancel()
		client := probeClient()
		defer client.CloseIdleConnections()
		ev := changeLibrary(ctx, action, path, file, l, client)
		if ctx.Err() != nil && ev.library == nil {
			ev.err = errors.New("已取消或超时，原库未变")
		}
		ev.libraryOp = true
		b.events <- ev
	}()
}
