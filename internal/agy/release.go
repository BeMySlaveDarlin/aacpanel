package agy

import (
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	"aacpanel/internal/agy/contract"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/stream"
)

// Release records the agy release a holder saw at ACP initialize beside the
// contract reference release this binary was built with. The collector copies
// it into the snapshot and the service warns once per new release that
// make agy-contract should be run.
type Release struct {
	At        int64  `json:"at"`
	Contour   string `json:"contour"`
	AgyHome   string `json:"agyHome"`
	Release   string `json:"release"`
	Reference string `json:"reference"`
}

// referenceRelease is read once from the contract reference embedded in this binary.
var referenceRelease = sync.OnceValue(func() string {
	ref, err := contract.Reference()
	if err != nil {
		return ""
	}
	return ref.Release()
})

// releaseKey mirrors codex-release naming: personal contour uses its contour
// name, while an account home of a working contour lives under contour/account.
func releaseKey(contour, home string) string {
	if c, agent, account, ok := contourhome.Parse(home); ok && agent == Agent && c != "" && account != "" {
		return c + "/" + account
	}
	return strings.TrimSpace(contour)
}

func recordRelease(contour, home, version string) {
	version = strings.TrimSpace(version)
	key := releaseKey(contour, home)
	if version == "" || key == "" {
		return
	}
	body, err := json.Marshal(Release{
		At:        time.Now().Unix(),
		Contour:   contour,
		AgyHome:   home,
		Release:   version,
		Reference: referenceRelease(),
	})
	if err == nil {
		err = stream.Keep(stream.AgyReleasePath(key), body)
	}
	if err != nil {
		log.Printf("agy %s: the release its holder runs was not written: %v", home, err)
	}
}
