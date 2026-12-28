package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"strings"
)

//go:embed ui/icon.png
var appIcon []byte

//go:embed ui/index.html
var html string

//go:embed ui/style.css
var css string

//go:embed ui/remote.js
var remoteJS string

//go:embed ui/remote.css
var remoteCSS string

//go:embed ui/cards.js
var cardsJS string

//go:embed ui/cards.css
var cardsCSS string

//go:embed ui/common.js
var common string

//go:embed ui/app.js
var js string

//go:embed ui/workspace.css
var workspaceCSS string

//go:embed ui/pricing.js
var pricingJS string

//go:embed ui/usage.js
var usageJS string

//go:embed ui/usage.css
var usageCSS string

//go:embed ui/models.js
var modelsJS string

//go:embed ui/models.css
var modelsCSS string

//go:embed ui/panel.html
var panelHTML string

//go:embed ui/panel.css
var panelCSS string

//go:embed ui/panel.js
var panelJS string

func document() string {
	return inline(html, css+usageCSS+workspaceCSS+modelsCSS, js+pricingJS+usageJS+modelsJS)
}
func panelDocument() string { return inline(panelHTML, panelCSS, panelJS) }
func inline(html, css, js string) string {
	js = common + cardsJS + remoteJS + js
	css += cardsCSS + remoteCSS
	digest := sha256.Sum256([]byte(js))
	return strings.NewReplacer("%%ICON%%", base64.StdEncoding.EncodeToString(appIcon), "%%STYLE%%", css, "%%APP%%", js, "%%HASH%%", base64.StdEncoding.EncodeToString(digest[:])).Replace(html)
}
