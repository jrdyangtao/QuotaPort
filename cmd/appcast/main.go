// Sign only the final DMG. Never put the signing seed in the source tree.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/jrdyangtao/QuotaPort/release"
)

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func read(path string) []byte { b, e := os.ReadFile(path); must(e); return b }
func main() {
	v := release.Current
	if len(os.Args) != 2 || os.Args[1] != "v"+v.Version {
		log.Fatal("tag does not match release/version.json")
	}
	seed, e := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(os.Getenv("SPARKLE_PRIVATE_KEY")))
	if e != nil || len(seed) != ed25519.SeedSize {
		log.Fatal("SPARKLE_PRIVATE_KEY must be a base64 Ed25519 seed")
	}
	key := ed25519.NewKeyFromSeed(seed)
	if !bytes.Equal(key.Public().(ed25519.PublicKey), release.PublicKey()) {
		log.Fatal("wrong signing key")
	}
	sign := func(b []byte) string { return base64.StdEncoding.EncodeToString(ed25519.Sign(key, b)) }
	image := read("downloads/" + release.Image)
	var notes bytes.Buffer
	must(xml.EscapeText(&notes, bytes.TrimSpace(read("release/notes.md"))))
	channel := ""
	if v.Beta() {
		channel = "<sparkle:channel>beta</sparkle:channel>"
	}
	data := []byte(fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <title>QuotaPort</title>
    <sparkle:bundleIdentifier>%s</sparkle:bundleIdentifier>
    <item>
      <title>QuotaPort %s</title>
      <pubDate>%s</pubDate>
      <sparkle:version>%d</sparkle:version>
      <sparkle:shortVersionString>%s</sparkle:shortVersionString>%s
      <sparkle:minimumSystemVersion>13.0</sparkle:minimumSystemVersion>
      <description sparkle:format="plain-text">%s</description>
      <enclosure url="%s" length="%d" type="application/octet-stream" sparkle:edSignature="%s"/>
    </item>
  </channel>
</rss>
`, release.Bundle, v.Version, time.Now().UTC().Format(time.RFC1123Z), v.Build, v.Version, channel, notes.String(), v.URL(), len(image), sign(image)))
	feed := append(data, []byte(fmt.Sprintf("%sedSignature: %s\nlength: %d\n-->\n", release.Marker, sign(data), len(data)))...)
	item, e := release.Parse(feed, v.Beta())
	must(e)
	if item.Version != v || !item.Verify(image) {
		log.Fatal("self verification failed")
	}
	must(os.WriteFile("downloads/appcast.xml", feed, 0644))
	var sums strings.Builder
	for _, name := range []string{"QuotaPort-arm64.pkg", release.Image, "appcast.xml"} {
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(read("downloads/"+name)), name)
	}
	must(os.WriteFile("downloads/SHA256SUMS", []byte(sums.String()), 0644))
}
