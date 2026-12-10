// Package policy decides which destinations a grading sandbox may reach.
//
// The default is deny. Each assignment lists the hosts its tests genuinely
// need (the weather project needs Open-Meteo; a data-structures assignment
// needs nothing), and a shared "common" list covers what every build needs,
// such as Maven Central when the mirror is not in use. Everything else,
// including pastebins, GitHub and the cloud metadata server, is refused.
package policy

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"sort"
	"strings"
)

// Rule allows one host pattern on a set of ports. Host is either an exact
// name ("api.open-meteo.com") or a wildcard that matches subdomains only
// ("*.googleapis.com" matches "storage.googleapis.com", not the apex).
// An empty Ports list means 443 only.
type Rule struct {
	Host  string `json:"host"`
	Ports []int  `json:"ports,omitempty"`
}

// Assignment is the egress allowlist for one autograded assignment.
type Assignment struct {
	Description string `json:"description"`
	Allow       []Rule `json:"allow"`
}

// Policy is the whole configuration file.
type Policy struct {
	Common      []Rule                `json:"common"`
	Assignments map[string]Assignment `json:"assignments"`
}

// Decision is the outcome of a check.
type Decision struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
	Rule    string `json:"rule,omitempty"`
}

// Load reads and validates a JSON policy file.
func Load(path string) (*Policy, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Parse validates a JSON policy document.
func Parse(b []byte) (*Policy, error) {
	var p Policy
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	if len(p.Assignments) == 0 {
		return nil, fmt.Errorf("policy: no assignments defined")
	}
	check := func(where string, rules []Rule) error {
		for _, r := range rules {
			h := normalize(r.Host)
			if h == "" || strings.Count(h, "*") > 1 || (strings.Contains(h, "*") && !strings.HasPrefix(h, "*.")) {
				return fmt.Errorf("policy: %s: bad host pattern %q", where, r.Host)
			}
			for _, port := range r.Ports {
				if port < 1 || port > 65535 {
					return fmt.Errorf("policy: %s: bad port %d", where, port)
				}
			}
		}
		return nil
	}
	if err := check("common", p.Common); err != nil {
		return nil, err
	}
	for name, a := range p.Assignments {
		if err := check(name, a.Allow); err != nil {
			return nil, err
		}
	}
	return &p, nil
}

// Known reports whether the assignment exists.
func (p *Policy) Known(assignment string) bool {
	_, ok := p.Assignments[assignment]
	return ok
}

// Names lists assignments in sorted order.
func (p *Policy) Names() []string {
	names := make([]string, 0, len(p.Assignments))
	for n := range p.Assignments {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func normalize(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

func (r Rule) matches(host string, port int) bool {
	pat := normalize(r.Host)
	ports := r.Ports
	if len(ports) == 0 {
		ports = []int{443}
	}
	portOK := false
	for _, p := range ports {
		if p == port {
			portOK = true
			break
		}
	}
	if !portOK {
		return false
	}
	if strings.HasPrefix(pat, "*.") {
		suffix := pat[1:] // ".example.com"
		return strings.HasSuffix(host, suffix) && len(host) > len(suffix)
	}
	return host == pat
}

func (r Rule) String() string {
	ports := r.Ports
	if len(ports) == 0 {
		ports = []int{443}
	}
	ps := make([]string, len(ports))
	for i, p := range ports {
		ps[i] = fmt.Sprint(p)
	}
	return r.Host + ":" + strings.Join(ps, ",")
}

// Check decides whether a sandbox grading assignment may connect to
// host:port. It looks only at the name the sandbox asked for; the gateway
// separately refuses names that resolve to private or link-local addresses.
func (p *Policy) Check(assignment, host string, port int) Decision {
	a, ok := p.Assignments[assignment]
	if !ok {
		return Decision{Reason: fmt.Sprintf("unknown assignment %q", assignment)}
	}
	h := normalize(host)
	if ip, err := netip.ParseAddr(strings.Trim(h, "[]")); err == nil {
		// Raw IPs bypass name-based rules, so they need an exact rule.
		for _, r := range append(append([]Rule{}, p.Common...), a.Allow...) {
			if normalize(r.Host) == ip.String() && r.matches(ip.String(), port) {
				return Decision{Allowed: true, Reason: "allowed by rule", Rule: r.String()}
			}
		}
		if ip.IsLinkLocalUnicast() {
			return Decision{Reason: "link-local address (cloud metadata server) is never reachable"}
		}
		return Decision{Reason: "raw IP destinations are not allowed"}
	}
	for _, r := range a.Allow {
		if r.matches(h, port) {
			return Decision{Allowed: true, Reason: "allowed for " + assignment, Rule: r.String()}
		}
	}
	for _, r := range p.Common {
		if r.matches(h, port) {
			return Decision{Allowed: true, Reason: "allowed for every build", Rule: r.String()}
		}
	}
	return Decision{Reason: fmt.Sprintf("%s:%d is not on the %s allowlist", h, port, assignment)}
}
