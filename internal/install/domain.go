package install

import "strings"

// ---- an own domain, a part of the kit ----

// domainPart is the person's domain: a reverse proxy of theirs reaches the
// panel, and the passkeys live at the domain.
type domainPart struct{}

func (domainPart) kit() Part {
	return Part{"domain", "Own domain", "behind your reverse proxy", GroupLegs, ""}
}

// wired is a public address in the .env, or else a passkey domain that is
// not this machine's and not a tailnet's.
func (domainPart) wired(_ Machine, _ Facts, e earlier) bool {
	if u := e.env["AACP_PUBLIC_URL"]; u != "" {
		return true
	}
	rp := e.env["AACP_RP_ID"]
	return rp != "" && rp != "localhost" && !strings.HasSuffix(rp, ".ts.net")
}

func (domainPart) asks() []string { return []string{"domain", "bind"} }

func (domainPart) questions(s *Survey) []Question {
	if !s.Has("domain") {
		return nil
	}
	domain := Question{
		ID: "domain", Tab: "Domain", Prompt: "Domain of the panel?", Form: One,
		Note: "The reverse proxy, the DNS record and the certificate stay yours; the panel only needs its address.",
		Own:  "Type the domain, like panel.example.org.", Flag: "--domain", Check: checkHost,
		Writes: []Target{{DotEnvFile, "AACP_PUBLIC_URL"}, {DotEnvFile, "AACP_RP_ID"}, {DotEnvFile, "AACP_RP_ORIGINS"}},
	}
	if d := s.domainWas(); d != "" {
		s.preferValue(&domain, d, "The current domain.")
	}
	bind := Question{
		ID: "bind", Tab: "Proxy", Prompt: "Where does your reverse proxy reach the panel?", Form: One,
		Own: typeOwn, Flag: "--bind", Writes: []Target{{DotEnvFile, "AACP_BIND"}},
	}
	for _, p := range s.Found.Proxies {
		bind.Options = append(bind.Options, Option{Value: p.Value, Detail: p.Source + ".", Source: p.Source})
	}
	s.prefer(&bind, DotEnvFile, "AACP_BIND", "The current address.")
	return []Question{domain, bind}
}

func (domainPart) values(s *Survey) [][]string {
	if !s.Has("domain") {
		return nil
	}
	return [][]string{{s.shown("domain", "domain "), s.shown("bind", "the proxy reaches ")}}
}

func (domainPart) dotEnv(s *Survey) (set []Var, drop []string) {
	if !s.Has("domain") {
		return nil, nil
	}
	set = append(set, Var{Key: "AACP_PUBLIC_URL", Value: "https://" + s.valueOr("domain", "")})
	if b, ok := s.Value("bind"); ok {
		set = append(set, Var{Key: "AACP_BIND", Value: b.Value})
	}
	return set, nil
}

func (domainPart) envKeys(*Survey) []string { return []string{"AACP_PUBLIC_URL", "AACP_BIND"} }

// passkeys are the domain's: it always reaches the main listener through its
// proxy.
func (domainPart) passkeys(s *Survey) (string, string, bool) {
	if !s.Has("domain") {
		return "", "", false
	}
	d := s.valueOr("domain", s.domainWas())
	if d == "" {
		d = "your domain"
	}
	return d, "the domain reaches the main listener", true
}

func (domainPart) steps(*Install, stage) []*Step                       { return nil }
func (domainPart) plan(*Survey) []PlanRow                              { return nil }
func (domainPart) mind(*Survey) []string                               { return nil }
func (domainPart) warnings(*Survey) []string                           { return nil }
func (domainPart) packages(*Survey) []string                           { return nil }
func (domainPart) services(*Survey) []string                           { return nil }
func (domainPart) containers(map[string]string) []string               { return nil }
func (domainPart) links(*Install, *Run, map[string]string) []chainLink { return nil }
func (domainPart) traces(*Install, *Run, stage) []trace                { return nil }
func (domainPart) undos() map[Kind]func(*Run, Entry) error             { return nil }
func (domainPart) removal(*Removal) []string                           { return nil }
func (domainPart) remove(*Removal, *Run) error                         { return nil }
func (domainPart) left(*Removal) []string                              { return nil }
func (domainPart) beyond(*Removal) []string                            { return nil }

// domainWas is the domain an earlier install serves the panel on: its
// public address, or else a passkey domain that is not this machine's and
// not a tailnet's.
func (s *Survey) domainWas() string {
	if u, ok := s.before(DotEnvFile, "AACP_PUBLIC_URL"); ok && u != "" {
		host := strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
		host, _, _ = strings.Cut(host, "/")
		host, _, _ = strings.Cut(host, ":")
		return host
	}
	if rp, ok := s.passkeyWas(); ok && rp != "localhost" && !strings.HasSuffix(rp, ".ts.net") {
		return rp
	}
	return ""
}
