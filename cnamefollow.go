// Package cnamefollow implements a CoreDNS plugin that re-resolves CNAME targets
// through CoreDNS's own server blocks when the target falls within configured
// authoritative zones. This solves cross-zone CNAME chasing in split-horizon
// DNS environments where the upstream resolver returns incorrect or incomplete
// answers for CNAME targets in internal zones.
package cnamefollow

import (
	"context"
	"strings"

	"github.com/coredns/coredns/plugin"
	clog "github.com/coredns/coredns/plugin/pkg/log"
	"github.com/coredns/coredns/plugin/pkg/nonwriter"
	"github.com/coredns/coredns/plugin/pkg/upstream"
	"github.com/coredns/coredns/request"
	"github.com/miekg/dns"
)

var log = clog.NewWithPlugin("cnamefollow")

// CnameFollow is a plugin that intercepts responses containing CNAME records
// whose targets fall within configured authoritative zones, and re-resolves
// those targets through CoreDNS's own server routing (which will match the
// appropriate server block for that zone).
type CnameFollow struct {
	Next     plugin.Handler
	Zones    []string
	upstream *upstream.Upstream
}

// New creates a new CnameFollow plugin instance.
func New(zones []string) *CnameFollow {
	// Ensure zones are FQDN with trailing dot for suffix matching.
	fqdnZones := make([]string, len(zones))
	for i, z := range zones {
		fqdnZones[i] = dns.Fqdn(z)
	}
	return &CnameFollow{
		Zones:    fqdnZones,
		upstream: upstream.New(),
	}
}

// Name implements the plugin.Handler interface.
func (c *CnameFollow) Name() string { return "cnamefollow" }

// ServeDNS implements the plugin.Handler interface.
func (c *CnameFollow) ServeDNS(ctx context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
	// Pass through CNAME-type queries — the client is explicitly asking for
	// the CNAME record itself, not the resolved target.
	if len(r.Question) > 0 && r.Question[0].Qtype == dns.TypeCNAME {
		return plugin.NextOrFailure(c.Name(), c.Next, ctx, w, r)
	}

	// Capture the response from downstream plugins (forward, etc.)
	nw := nonwriter.New(w)
	rcode, err := plugin.NextOrFailure(c.Name(), c.Next, ctx, nw, r)
	if err != nil {
		return rcode, err
	}

	msg := nw.Msg
	if msg == nil {
		return rcode, nil
	}

	// Look for a CNAME in the answer whose target is in one of our zones.
	target, idx := c.findRetryTarget(msg)
	if target == "" {
		// No CNAME targets in our zones — pass through as-is.
		return rcode, w.WriteMsg(msg)
	}

	log.Debugf("CNAME target %s is in authoritative zone, re-resolving", target)

	// Re-resolve the CNAME target through CoreDNS's server.ServeDNS(),
	// which will route to the correct server block for the target's zone.
	state := request.Request{W: w, Req: r}
	resp, resolveErr := c.upstream.Lookup(ctx, state, target, state.QType())
	if resolveErr != nil || resp == nil || len(resp.Answer) == 0 {
		log.Debugf("re-resolve of %s failed or returned no answers, returning original response", target)
		return rcode, w.WriteMsg(msg)
	}

	// Stitch the response: keep original CNAMEs up to and including the one
	// that pointed into our zone, then append the re-resolved answers.
	msg.Answer = append(msg.Answer[:idx+1], resp.Answer...)
	msg.Rcode = dns.RcodeSuccess
	// Clear the authority section — we have a complete answer now.
	msg.Ns = nil

	return rcode, w.WriteMsg(msg)
}

// findRetryTarget walks the answer section looking for a CNAME record whose
// target falls within one of the configured authoritative zones. Returns the
// target name and the index of the CNAME record, or ("", -1) if none found.
func (c *CnameFollow) findRetryTarget(msg *dns.Msg) (string, int) {
	for i, rr := range msg.Answer {
		cname, ok := rr.(*dns.CNAME)
		if !ok {
			continue
		}
		target := strings.ToLower(cname.Target)
		for _, zone := range c.Zones {
			if dns.IsSubDomain(zone, target) {
				return cname.Target, i
			}
		}
	}
	return "", -1
}
