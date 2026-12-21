// Verify an offline-signed appcast and DMG before staging a release.
package main

import (
	"log"
	"os"

	"github.com/jrdyangtao/QuotaPort/release"
)

func read(name string) []byte {
	b, e := os.ReadFile("downloads/" + name)
	if e != nil {
		log.Fatal(e)
	}
	return b
}
func main() {
	v := release.Current
	item, err := release.Parse(read("appcast.xml"), v.Beta())
	if err != nil || item.Version != v || !item.Verify(read(release.Image)) {
		log.Fatal("untrusted feed, wrong version or invalid DMG signature")
	}
	log.Print("Verified feed and image for QuotaPort ", v.Version)
}
