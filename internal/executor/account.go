package executor

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"aacpanel/internal/action"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/hostpaths"
)

// accountHome makes the home of an account of a working contour, or looks
// at it, under the panel's root of this host: the path is the host's to
// build, from the names the request carries. The homes come with that root,
// and a host whose panel has none yet has nowhere to put them.
func accountHome(req action.Request) (string, error) {
	paths := hostpaths.New(os.Getenv)
	if paths.Layout() != 1 {
		return "", action.ErrNoLayout
	}
	agent, err := contourhome.Of(paths.Root(), req.Account.Contour, req.Account.Agent)
	if err != nil {
		return "", err
	}
	home := action.AccountHome{Dir: agent.Account(req.Target)}
	var r contourhome.Result
	if req.Kind == action.AccountMake {
		r, err = agent.Make(req.Target)
	} else if r, err = agent.Look(req.Target); errors.Is(err, fs.ErrNotExist) {
		home.Missing, err = true, nil
	}
	if err != nil {
		return "", err
	}
	home.Linked, home.Unlinked, home.Returned, home.Detached, home.Foreign = r.Linked, r.Unlinked, r.Returned, r.Detached, r.Foreign
	raw, err := json.Marshal(home)
	return string(raw), err
}
