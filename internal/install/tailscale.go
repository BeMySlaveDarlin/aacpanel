package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// ---- S11: the tailnet node, a part of the kit ----

// TSNode is the line of the node in the tailnet; the admin console removes it.
const TSNode Kind = "tsnode"

const (
	tsContainer = "aacpanel-tailscale"
	// TSVolume keeps the node's keys and its name in the tailnet.
	TSVolume = Project + "_aacpanel-ts-state"
	// tsWait is how long a node gets to sign in with its key.
	tsWait = 90 * time.Second
)

// tailscalePart is the tailnet: a node beside the stack that signs in with a
// one-time key and proxies to the panel — the way in that holds the
// passkeys, or a leg beside a domain.
type tailscalePart struct{}

func (tailscalePart) kit() Part {
	return Part{"tailscale", "Tailscale", "your phone from anywhere, through your tailnet", GroupLegs, ""}
}

func (tailscalePart) wired(_ Machine, _ Facts, e earlier) bool { return e.env["AACP_TAILSCALE"] == "1" }

func (tailscalePart) asks() []string { return []string{"tskey", "tsname"} }

func (tailscalePart) questions(s *Survey) []Question {
	if !s.Has("tailscale") {
		return nil
	}
	var qs []Question
	// The key is asked for until the node signs in: the installer's step
	// wipes it from .env then, so a key it left there is one that did not
	// take. An install by hand keeps its key after the node is in.
	v, _ := s.before(DotEnvFile, "AACP_TAILSCALE")
	left, _ := s.before(DotEnvFile, "TS_AUTHKEY")
	if v != "1" || (s.Facts.Mode == Upgrade && strings.TrimSpace(left) != "") {
		qs = append(qs, Question{
			ID: "tskey", Tab: "Tailscale key", Form: Secret, Required: true,
			Prompt: "Tailscale auth key (one-time, admin console → Settings → Keys)",
			Note:   "Turn on MagicDNS and HTTPS Certificates in the tailnet's DNS page first. The key is used once and wiped after the node signs in.",
			Flag:   "--ts-authkey-file", Writes: []Target{{DotEnvFile, "TS_AUTHKEY"}},
			Check: func(v string) error {
				if !strings.HasPrefix(v, "tskey-") {
					return errors.New("a Tailscale auth key starts with tskey-")
				}
				return nil
			},
		})
	}
	name := Question{
		ID: "tsname", Tab: "Node", Prompt: "Node name in the tailnet?", Form: One,
		Options: []Option{{Value: "aacpanel", Source: "the compose file",
			Detail: "The phone opens https://<name>.<your tailnet>.ts.net."}},
		Own: typeOwn, Flag: "--ts-hostname", Check: checkHost, Writes: []Target{{DotEnvFile, "AACP_TS_HOSTNAME"}},
	}
	s.prefer(&name, DotEnvFile, "AACP_TS_HOSTNAME", "The current node name.")
	return append(qs, name)
}

func (tailscalePart) steps(in *Install, at stage) []*Step {
	if at != stageStack || !in.S.Has("tailscale") {
		return nil
	}
	return []*Step{in.tailscaleStep()}
}

func (tailscalePart) values(s *Survey) [][]string {
	if !s.Has("tailscale") {
		return nil
	}
	key := ""
	if _, ok := s.Value("tskey"); ok {
		key = "auth key " + SecretShown
	}
	return [][]string{{s.shown("tsname", "tailscale node "), key}}
}

func (tailscalePart) warnings(s *Survey) []string {
	if !s.Has("tailscale") {
		return nil
	}
	return []string{"the tailnet auth key is spent: a node made again needs a new key"}
}

// envKeys are the keys its step writes; turning it off still takes them
// back with the rest of .env.
func (tailscalePart) envKeys(*Survey) []string {
	return []string{"AACP_TAILSCALE", "AACP_TS_HOSTNAME", "AACP_TS_SERVE", "AACP_TS_ADDR", "AACP_TS_URL", "TS_AUTHKEY"}
}

func (tailscalePart) services(s *Survey) []string {
	if !s.Has("tailscale") {
		return nil
	}
	return []string{"tailscale"}
}

func (tailscalePart) containers(env map[string]string) []string {
	if env["AACP_TAILSCALE"] != "1" {
		return nil
	}
	return []string{tsContainer}
}

// passkeys are the node's name in the tailnet, which is known only once the
// node signs in; beside a domain the passkeys are the domain's.
func (tailscalePart) passkeys(s *Survey) (string, string, bool) {
	if !s.Has("tailscale") || s.tsLeg() {
		return "", "", false
	}
	return s.valueOr("tsname", "aacpanel") + ".<tailnet>.ts.net", "the tailnet node proxies to the main listener", true
}

func (tailscalePart) links(in *Install, r *Run, env map[string]string) []chainLink {
	if env["AACP_TAILSCALE"] != "1" {
		return nil
	}
	return []chainLink{in.tailnetLink(r)}
}

// traces are the node's volume, beside the database's.
func (tailscalePart) traces(in *Install, r *Run, at stage) []trace {
	if at != stageStack {
		return nil
	}
	if _, err := r.Exec(Cmd{Argv: in.docker("volume", "inspect", TSVolume), Quiet: true, Limit: time.Minute}); err != nil {
		return nil
	}
	return []trace{{Volume, TSVolume, "data"}}
}

func (tailscalePart) undos() map[Kind]func(*Run, Entry) error {
	return map[Kind]func(*Run, Entry) error{TSNode: undoTSNode}
}

// beyond is the node, which stays in the tailnet.
func (tailscalePart) beyond(rm *Removal) []string {
	var out []string
	for _, e := range rm.of(TSNode) {
		out = append(out, "the node "+e.Target+" in the tailnet: the admin console, Machines")
	}
	return out
}

func (tailscalePart) plan(*Survey) []PlanRow           { return nil }
func (tailscalePart) mind(*Survey) []string            { return nil }
func (tailscalePart) dotEnv(*Survey) ([]Var, []string) { return nil, nil }
func (tailscalePart) packages(*Survey) []string        { return nil }
func (tailscalePart) removal(*Removal) []string        { return nil }
func (tailscalePart) remove(*Removal, *Run) error      { return nil }
func (tailscalePart) left(*Removal) []string           { return nil }

// tsStatus is what tailscale status says of the node.
type tsStatus struct {
	BackendState string
	Self         struct {
		DNSName string
	}
	CertDomains []string
}

func (s tsStatus) dns() string { return strings.TrimSuffix(s.Self.DNSName, ".") }

// tsStatus asks the node in its container; a container that is not up
// answers nothing.
func (in *Install) tsStatus(r *Run) (tsStatus, bool) {
	out, err := r.Exec(Cmd{Argv: in.docker("exec", tsContainer, "tailscale", "status", "--json"), Quiet: true, Limit: 30 * time.Second})
	var st tsStatus
	if err != nil || json.Unmarshal([]byte(out), &st) != nil {
		return tsStatus{}, false
	}
	return st, true
}

// tsLeg tells whether the node is a further way in beside a domain, with a
// listener of its own, rather than the way in and the home of the passkeys.
func (s *Survey) tsLeg() bool { return s.Has("domain") }

// tsWant are the keys of .env the node's name gives: the passkey address
// when the tailnet is the way in, the address of its listener when it is a
// leg beside a domain.
func (in *Install) tsWant(dns string) (set []Var, drop []string) {
	set = []Var{{Key: "AACP_TAILSCALE", Value: "1"}, {Key: "AACP_TS_HOSTNAME", Value: in.S.valueOr("tsname", "aacpanel")}}
	if in.S.tsLeg() {
		set = append(set, Var{Key: "AACP_TS_SERVE", Value: "./deploy/tailscale/serve-leg.json"}, Var{Key: "AACP_TS_ADDR", Value: ":8778"})
		if dns != "" {
			set = append(set, Var{Key: "AACP_TS_URL", Value: "https://" + dns})
		}
		return set, nil
	}
	if dns != "" {
		set = append(set, Var{Key: "AACP_RP_ID", Value: dns}, Var{Key: "AACP_RP_ORIGINS", Value: "https://" + dns})
	}
	return set, []string{"AACP_TS_SERVE", "AACP_TS_ADDR", "AACP_TS_URL"}
}

// tsTarget is where the node's serve proxies: the main listener, or the
// listener of the leg.
func (in *Install) tsTarget() string {
	if in.S.tsLeg() {
		return "http://aacpanel:8778"
	}
	return fmt.Sprintf("http://aacpanel:%d", PortPanel)
}

func (in *Install) template() []byte {
	raw, _ := in.M.ReadFile(filepath.Join(in.clone(), ".env.example"))
	return raw
}

func (in *Install) tailscaleStep() *Step {
	return &Step{ID: "tailscale", Title: "Tailscale",
		Done: func(r *Run) (bool, error) {
			st, ok := in.tsStatus(r)
			if !ok || st.BackendState != "Running" || st.dns() == "" {
				return false, nil
			}
			raw, env, err := in.readEnv(r)
			if err != nil || strings.TrimSpace(env["TS_AUTHKEY"]) != "" {
				return false, nil
			}
			set, drop := in.tsWant(st.dns())
			return len(changed(env, set)) == 0 && len(live(raw, drop)) == 0, nil
		},
		Apply: func(r *Run) error {
			raw, _, err := in.readEnv(r)
			if err != nil {
				return err
			}
			set, drop := in.tsWant("")
			if g, ok := in.S.Value("tskey"); ok && g.Value != "" {
				r.Hide(g.Value)
				set = append(set, Var{Key: "TS_AUTHKEY", Value: g.Value})
			}
			if err := writeFile(in.dotEnvPath(), Edit(raw, set, drop, in.template()), 0o600); err != nil {
				return err
			}
			if _, err := r.Exec(Cmd{Argv: in.docker("volume", "inspect", TSVolume), Quiet: true, Limit: time.Minute}); err != nil {
				if err := r.Once(Volume, TSVolume, "data"); err != nil {
					return err
				}
			}
			if err := r.Once(TSNode, in.S.valueOr("tsname", "aacpanel"), ""); err != nil {
				return err
			}
			if _, err := r.Exec(Cmd{Argv: in.docker("compose", "up", "-d", "tailscale"), Dir: in.clone()}); err != nil {
				why, fix := stackDiagnosis(err)
				return fail(why, err, fix...)
			}
			var st tsStatus
			up, err := r.Until(tsWait, 3*time.Second, func() (bool, error) {
				s, ok := in.tsStatus(r)
				st = s
				return ok && s.BackendState == "Running", nil
			})
			if err != nil {
				return err
			}
			if !up {
				logs, _ := r.Exec(Cmd{Argv: in.docker("logs", "--tail", "20", tsContainer), Limit: time.Minute})
				state := st.BackendState
				if state == "" {
					state = "no answer"
				}
				return &Failed{Diagnosis: fmt.Sprintf("the tailnet node did not sign in in %d s (%s): the auth key expired, or a one-time key was used already", int(tsWait.Seconds()), state),
					Fix:  []string{"Make a new key in the admin console (Settings → Keys) and run ./install.sh again: it asks for the key while the node is not in."},
					Tail: lastLines(logs, tailLines)}
			}
			if st.dns() == "" || len(st.CertDomains) == 0 {
				return &Failed{Diagnosis: "the tailnet gives the node no name with a certificate",
					Fix: []string{"Enable MagicDNS and HTTPS Certificates in the tailnet admin console → DNS, then run ./install.sh again."}}
			}
			// The node is in: the key has done its work and leaves .env,
			// and the panel learns the name it is reached by.
			raw, _, err = in.readEnv(r)
			if err != nil {
				return err
			}
			set, drop = in.tsWant(st.dns())
			if err := writeFile(in.dotEnvPath(), Edit(raw, set, append(drop, "TS_AUTHKEY"), in.template()), 0o600); err != nil {
				return err
			}
			if _, err := r.Exec(Cmd{Argv: in.docker("compose", "up", "-d"), Dir: in.clone()}); err != nil {
				why, fix := stackDiagnosis(err)
				return fail(why, err, fix...)
			}
			return nil
		},
		Verify: func(r *Run) error {
			_, env, err := in.readEnv(r)
			if err != nil {
				return err
			}
			if err := in.panelUp(r, env); err != nil {
				return err
			}
			st, ok := in.tsStatus(r)
			if !ok || st.BackendState != "Running" {
				return &Failed{Diagnosis: "the tailnet node is not running after the panel came up: docker logs " + tsContainer}
			}
			serve, err := r.Exec(Cmd{Argv: in.docker("exec", tsContainer, "tailscale", "serve", "status"), Limit: 30 * time.Second})
			if err != nil || !strings.Contains(serve, in.tsTarget()) {
				return &Failed{Diagnosis: "tailscale serve does not proxy to " + in.tsTarget() + ": docker exec " + tsContainer + " tailscale serve status",
					Tail: lastLines(serve, tailLines)}
			}
			r.Say(Pass, fmt.Sprintf("node %s running · https://%s proxies to %s", st.dns(), st.dns(), in.tsTarget()))
			return nil
		},
		Undo: UndoKind,
	}
}

func (in *Install) tailnetLink(r *Run) chainLink {
	st, ok := in.tsStatus(r)
	const fix = "docker logs aacpanel-tailscale; MagicDNS and HTTPS Certificates on in the tailnet's DNS page."
	if !ok || st.BackendState != "Running" {
		return broken(fix, "tailscale: the node is %s", orNone(st.BackendState))
	}
	serve, err := r.Exec(Cmd{Argv: in.docker("exec", tsContainer, "tailscale", "serve", "status"), Limit: 30 * time.Second})
	if err != nil || !strings.Contains(serve, in.tsTarget()) {
		return broken(fix, "tailscale: %s running, and serve does not point at the panel", st.dns())
	}
	return pass("tailscale: %s running, serve points at the panel", st.dns())
}

func undoTSNode(r *Run, e Entry) error {
	r.Say(Note, "the node "+e.Target+" stays in the tailnet: remove it in the admin console, Machines")
	return nil
}
