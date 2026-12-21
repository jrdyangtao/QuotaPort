package release

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func TestSignedFeed(t *testing.T) {
	pub, priv, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	sign := func(body string) string { return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(body))) }
	feed := func(body string) []byte {
		return []byte(fmt.Sprintf("%s%sedSignature: %s\nlength: %d\n-->\n", body, Marker, sign(body), len(body)))
	}
	image := "DMG"
	for _, v := range []Version{{"2.0.1", 20}, {"2.1.0-beta.1", 21}} {
		channel := ""
		if v.Beta() {
			channel = "<sparkle:channel>beta</sparkle:channel>"
		}
		body := fmt.Sprintf(`<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel><sparkle:bundleIdentifier>%s</sparkle:bundleIdentifier>
 <item><sparkle:version>%d</sparkle:version><sparkle:shortVersionString>%s</sparkle:shortVersionString>%s<description>新版本 &amp; 说明</description><enclosure url="%s" length="3" sparkle:edSignature="%s"/></item></channel></rss>
`, Bundle, v.Build, v.Version, channel, v.URL(), sign(image))
		data := feed(body)
		item, e := parse(data, v.Beta(), pub)
		if e != nil || item.Version != v || item.Notes != "新版本 & 说明" || item.Length != 3 || !verify(pub, []byte(image), item.Signature) {
			t.Fatal("valid signed feed rejected", e)
		}
		if verify(pub, []byte("BAD"), item.Signature) || item.Verify([]byte(image)) {
			t.Fatal("invalid image or key was accepted")
		}
		if _, e = parse(data, !v.Beta(), pub); e == nil {
			t.Fatal("wrong channel accepted")
		}
		if _, e = Parse(data, v.Beta()); e == nil {
			t.Fatal("accepted another signing key")
		}
		data[1] ^= 1
		for _, bad := range [][]byte{data, []byte(body), feed(strings.Replace(body, Bundle, "wrong", 1)), feed(strings.Replace(body, Project, "https://example.org", 1)), feed(strings.Replace(body, `length="3"`, `length="-1"`, 1))} {
			if _, e = parse(bad, v.Beta(), pub); e == nil {
				t.Fatal("invalid feed")
			}
		}
	}
}
