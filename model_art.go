package main

import (
	"bytes"
	"crypto/rand"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// The model never supplies a document to WebKit. Parse one small XML tree,
// reconstruct a limited geometry language, and display only as an image.
// No text, HTML, style, URLs, references, fonts, events or arbitrary SMIL.
type artSummary struct {
	Ref, Digest, Challenge, Note string
	Animated                     bool
}

var errArt = errors.New("作品不完整、超限或含不支持的元素；仅接受受限 SVG 几何图形及旋转/平移动画，未预览原文")

const artSize = 96 << 10

func artPrompt() string {
	var b [5]byte
	rand.Read(b[:])
	pick := func(i int, choices string) string { v := strings.Split(choices, "/"); return v[int(b[i])%len(v)] }
	return fmt.Sprintf("画一只长喙鹈鹕骑自行车的二维无缝循环动画，清晰画出踩踏和车轮旋转；%s、%s、%s、%s、%s。挑战号 %s（无需画文字）。只输出一个完整的内联 <svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 800 500\">…</svg>，无 HTML、脚本、CSS、外链、文字、引用和代码围栏。仅用 g,path,circle,ellipse,rect,line,polyline,polygon，纯色 fill/stroke、数值坐标、transform 只用 translate/rotate。动画仅用子元素 animateTransform，attributeName=\"transform\"，type 为 rotate 或 translate，只用 from/to 数字、dur 秒（0.5–30s）、repeatCount=\"indefinite\"；每组一个。精简路径，确保闭合。", pick(0, "戴橙色骑行帽/戴绿色鸭舌帽/戴紫色护目镜/戴蓝白水手帽"), pick(1, "车篮装着梨/后座一只小狗/车篮载着南瓜/车后绑着画板"), pick(2, "沿盐湖骑行/经过山间风车/穿过椰林/穿过金色麦田"), pick(3, "湖蓝车架/珊瑚色车架/柠檬黄车架/深绿车架"), pick(4, "两只风筝/三片飘叶/远方的帆船/两朵云"), rand.Text()[:9])
}
func (r *modelReport) draw(call func(string, string) (string, *probeUsage)) {
	a := &artSummary{Challenge: artPrompt(), Note: "绘图未完成，不参与评分"}
	r.Art = a
	text, _ := call("art", a.Challenge)
	if text == "" {
		return
	}
	raw, animated, e := sanitizeArt([]byte(text))
	if e != nil {
		a.Note = e.Error()
		r.sample(a.Note, false)
		return
	}
	a.Ref = identity("art-v1", rand.Text())
	a.Digest = checksum(raw)
	a.Animated = animated
	a.Note = "已净化 · 循环动画 · 仅供人工比较"
	if !animated {
		a.Note = "安全静态预览 · 未检测到允许的动画"
	}
	r.artwork = raw
	r.sample(a.Note, true)
}

var (
	artColor     = regexp.MustCompile(`^(#[a-fA-F0-9]{3,8}|[a-zA-Z]{1,24})$`)
	artPath      = regexp.MustCompile(`^[ MmLlHhVvQqTtCcSsAaZz0-9.,+\-\r\n\t]+$`)
	artNumber    = regexp.MustCompile(`[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)`)
	artTransform = regexp.MustCompile(`^(?:\s*(?:translate|rotate)\([0-9.,+\s-]+\)\s*){1,4}$`)
	artReference = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

func numbersOK(x string, lo, hi int) bool {
	fields := strings.Fields(strings.ReplaceAll(x, ",", " "))
	if len(fields) < lo || len(fields) > hi {
		return false
	}
	for _, f := range fields {
		v, e := strconv.ParseFloat(f, 64)
		if e != nil || math.IsNaN(v) || math.Abs(v) > 10000 || !artNumber.MatchString(f) || artNumber.FindString(f) != f {
			return false
		}
	}
	return true
}
func allowedArtAttr(k, x string) bool {
	switch k {
	case "xmlns":
		return x == "http://www.w3.org/2000/svg"
	case "viewBox":
		if !numbersOK(x, 4, 4) {
			return false
		}
		for _, z := range strings.Fields(strings.ReplaceAll(x, ",", " "))[2:] {
			v, _ := strconv.ParseFloat(z, 64)
			if v < 1 || v > 4096 {
				return false
			}
		}
		return true
	case "d", "transform":
		if len(x) > 8192 || k == "d" && !artPath.MatchString(x) || k == "transform" && !artTransform.MatchString(x) {
			return false
		}
		for _, v := range artNumber.FindAllString(x, -1) {
			if !numbersOK(v, 1, 1) {
				return false
			}
		}
		return true
	case "points":
		return numbersOK(x, 4, 512)
	case "fill", "stroke":
		return artColor.MatchString(x)
	case "stroke-linecap", "stroke-linejoin", "fill-rule":
		return x == "round" || x == "butt" || x == "square" || x == "miter" || x == "bevel" || x == "nonzero" || x == "evenodd"
	case "x", "y", "x1", "x2", "y1", "y2", "cx", "cy", "width", "height", "r", "rx", "ry", "opacity", "fill-opacity", "stroke-opacity", "stroke-width":
		return numbersOK(x, 1, 1)
	}
	return false
}
func validMotion(a map[string]string) bool {
	if len(a) != 6 || a["attributeName"] != "transform" || a["repeatCount"] != "indefinite" || !strings.HasSuffix(a["dur"], "s") {
		return false
	}
	d := strings.TrimSuffix(a["dur"], "s")
	v, _ := strconv.ParseFloat(d, 64)
	if !numbersOK(d, 1, 1) || v < 0.5 || v > 30 {
		return false
	}
	for _, x := range []string{a["from"], a["to"]} {
		switch a["type"] {
		case "rotate":
			if !numbersOK(x, 1, 1) && !numbersOK(x, 3, 3) {
				return false
			}
		case "translate":
			if !numbersOK(x, 1, 2) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
func sanitizeArt(raw []byte) ([]byte, bool, error) {
	if len(raw) == 0 || len(raw) > artSize {
		return nil, false, errArt
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	var b strings.Builder
	var stack []string
	nodes, motions, shapes := 0, 0, 0
	for {
		tok, e := d.RawToken()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, false, errArt
		}
		switch el := tok.(type) {
		case xml.StartElement:
			name := el.Name.Local
			nodes++
			if nodes > 500 || len(stack) > 16 || len(el.Attr) > 22 || el.Name.Space != "" || len(stack) == 0 && (nodes != 1 || name != "svg") || len(stack) > 0 && stack[len(stack)-1] == "animateTransform" {
				return nil, false, errArt
			}
			switch name {
			case "svg":
				if nodes != 1 {
					return nil, false, errArt
				}
			case "g":
			case "animateTransform":
				motions++
				if motions > 16 || len(stack) < 2 {
					return nil, false, errArt
				}
			case "path", "rect", "circle", "ellipse", "line", "polyline", "polygon":
				shapes++
			default:
				return nil, false, errArt
			}
			a := map[string]string{}
			b.WriteString("<" + name)
			if name == "svg" {
				b.WriteString(` xmlns="http://www.w3.org/2000/svg"`)
			}
			for _, attr := range el.Attr {
				k, x := attr.Name.Local, strings.TrimSpace(attr.Value)
				if strings.IndexFunc(x, func(c rune) bool { return c > 126 }) >= 0 || attr.Name.Space != "" || x == "" || a[k] != "" || name != "animateTransform" && !allowedArtAttr(k, x) {
					return nil, false, errArt
				}
				a[k] = x
				if k == "xmlns" {
					if name != "svg" {
						return nil, false, errArt
					}
					continue
				}
				if name == "svg" && (k == "width" || k == "height") {
					continue
				}
				b.WriteString(" " + k + `="`)
				xml.EscapeText(&b, []byte(x))
				b.WriteString(`"`)
			}
			if name == "animateTransform" && !validMotion(a) || name == "svg" && a["viewBox"] == "" {
				return nil, false, errArt
			}
			b.WriteString(">")
			stack = append(stack, name)
		case xml.EndElement:
			if len(stack) == 0 || el.Name.Space != "" || stack[len(stack)-1] != el.Name.Local {
				return nil, false, errArt
			}
			b.WriteString("</" + el.Name.Local + ">")
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(bytes.TrimSpace(el)) != 0 {
				return nil, false, errArt
			}
		case xml.Comment: // removed
		default:
			return nil, false, errArt
		}
	}
	if len(stack) != 0 || shapes == 0 || b.Len() > artSize {
		return nil, false, errArt
	}
	return []byte(b.String()), motions > 0, nil
}
func (b *modelBook) artDir(create bool) (*localVault, error) {
	base := localVault{filepath.Dir(b.path)}
	if err := base.checkDirectory(create); err != nil {
		return nil, err
	}
	v := &localVault{filepath.Join(base.dir, "Artwork")}
	if e := v.checkDirectory(create); e != nil {
		return nil, e
	}
	return v, nil
}
func (b *modelBook) saveArt(r *modelReport) {
	if r.Art == nil || len(r.artwork) == 0 {
		return
	}
	defer func() { r.artwork = nil }()
	v, e := b.artDir(true)
	if e != nil || !artReference.MatchString(r.Art.Ref) || v.write(v.path(r.Art.Ref), r.artwork, true) != nil {
		r.Art.Ref = ""
		r.Art.Note = "作品保存失败；请检查隔离目录权限"
	}
}
func (b *modelBook) deleteArt(a *artSummary) error {
	if a == nil || !artReference.MatchString(a.Ref) {
		return nil
	}
	v, e := b.artDir(false)
	if e == nil {
		e = os.Remove(v.path(a.Ref))
	}
	if os.IsNotExist(e) {
		return nil
	}
	return e
}
func (b *modelBook) artAction(action, ref, downloads string) (string, []byte) {
	const fail = "作品不存在、校验失败或目录权限不安全"
	if !artReference.MatchString(ref) {
		return fail, nil
	}
	for i := range b.history {
		a := b.history[i].Art
		if a == nil || a.Ref != ref {
			continue
		}
		if action == "artRemove" {
			if b.blocked || b.cancel != nil || b.deleteArt(a) != nil {
				return "无法清理作品", nil
			}
			a.Ref = ""
			a.Note = "作品已清理"
			if !b.persist() {
				return "文件已删除，历史未写回", nil
			}
			return a.Note, nil
		}
		v, e := b.artDir(false)
		if e != nil {
			return fail, nil
		}
		p := v.path(ref)
		if loginFile(p) != nil {
			return fail, nil
		}
		raw, e := readLibraryData(p, artSize, true)
		if e != nil || checksum(raw) != a.Digest {
			return fail, nil
		}
		safe, _, e := sanitizeArt(raw)
		if e != nil || !bytes.Equal(raw, safe) {
			return fail, nil
		}
		if action == "artRead" {
			return a.Note, safe
		}
		if action != "artExport" {
			return fail, nil
		}
		dir, e := filepath.EvalSymlinks(downloads)
		if e != nil || dir != downloads {
			return fail, nil
		}
		name := "QuotaPort-" + ref + ".svg"
		out := localVault{dir}
		if out.write(filepath.Join(dir, name), safe, true) != nil {
			return "导出失败（不覆盖同名文件）", nil
		}
		return "已导出净化 SVG 至下载文件夹 · " + name, nil
	}
	return fail, nil
}

func (r *modelReport) embeddedArt(html string) {
	a := &artSummary{Challenge: "Chanshui · 本轮鹈鹕", Note: errArt.Error()}
	r.Art = a
	r.artwork = nil
	// Never parse HTML as a document. Keep one bounded SVG only, reconstruct
	// strictly whitelisted geometry and discard all surrounding markup.
	i, j := strings.Index(html, "<svg"), strings.Index(html, "</svg>")
	if i < 0 || j < i || j+6-i > artSize || strings.Count(html, "<svg") != 1 {
		return
	}
	raw, animated, e := sanitizeArt([]byte(html[i : j+6]))
	if e != nil {
		return
	}
	a.Ref = identity("art-v1", rand.Text())
	a.Digest = checksum(raw)
	a.Animated = animated
	a.Note = "原版鹈鹕 · 仅展示净化几何图像，已丢弃 HTML"
	r.artwork = raw
}
