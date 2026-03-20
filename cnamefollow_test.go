package cnamefollow

import (
	"context"
	"testing"

	"github.com/coredns/caddy"
	"github.com/coredns/coredns/plugin/pkg/dnstest"
	"github.com/coredns/coredns/plugin/test"
	"github.com/miekg/dns"
)

// mockHandler returns a canned response when ServeDNS is called.
type mockHandler struct {
	resp *dns.Msg
}

func (m *mockHandler) ServeDNS(_ context.Context, w dns.ResponseWriter, r *dns.Msg) (int, error) {
	if m.resp != nil {
		resp := m.resp.Copy()
		resp.SetReply(r)
		resp.Answer = m.resp.Answer
		resp.Ns = m.resp.Ns
		w.WriteMsg(resp)
		return dns.RcodeSuccess, nil
	}
	return dns.RcodeServerFailure, nil
}

func (m *mockHandler) Name() string { return "mock" }

func TestCnameFollow_NoRetryNeeded(t *testing.T) {
	cr := New([]string{"internal.example.com"})
	cr.Next = &mockHandler{
		resp: &dns.Msg{
			Answer: []dns.RR{
				test.A("app.example.com. 30 IN A 1.2.3.4"),
			},
		},
	}

	rec := dnstest.NewRecorder(&test.ResponseWriter{})
	req := new(dns.Msg)
	req.SetQuestion("app.example.com.", dns.TypeA)

	cr.ServeDNS(context.Background(), rec, req)

	if len(rec.Msg.Answer) != 1 {
		t.Fatalf("expected 1 answer, got %d", len(rec.Msg.Answer))
	}
	if _, ok := rec.Msg.Answer[0].(*dns.A); !ok {
		t.Fatal("expected A record")
	}
}

func TestCnameFollow_CnameNotInZone(t *testing.T) {
	cr := New([]string{"internal.example.com"})
	cr.Next = &mockHandler{
		resp: &dns.Msg{
			Answer: []dns.RR{
				test.CNAME("foo.example.com. 30 IN CNAME bar.example.com."),
				test.A("bar.example.com. 30 IN A 1.2.3.4"),
			},
		},
	}

	rec := dnstest.NewRecorder(&test.ResponseWriter{})
	req := new(dns.Msg)
	req.SetQuestion("foo.example.com.", dns.TypeA)

	cr.ServeDNS(context.Background(), rec, req)

	if len(rec.Msg.Answer) != 2 {
		t.Fatalf("expected 2 answers, got %d", len(rec.Msg.Answer))
	}
}

func TestCnameFollow_PassthroughCnameTypeQuery(t *testing.T) {
	cr := New([]string{"internal.example.com"})
	cr.Next = &mockHandler{
		resp: &dns.Msg{
			Answer: []dns.RR{
				test.CNAME("foo.external.net. 30 IN CNAME bar.internal.example.com."),
			},
		},
	}

	rec := dnstest.NewRecorder(&test.ResponseWriter{})
	req := new(dns.Msg)
	req.SetQuestion("foo.external.net.", dns.TypeCNAME)

	cr.ServeDNS(context.Background(), rec, req)

	if len(rec.Msg.Answer) != 1 {
		t.Fatalf("expected 1 answer (CNAME only), got %d", len(rec.Msg.Answer))
	}
}

func TestFindRetryTarget(t *testing.T) {
	cr := New([]string{"internal.example.com", "corp.example.com", "apps.example.com"})

	tests := []struct {
		name       string
		answers    []dns.RR
		wantTarget string
		wantIdx    int
	}{
		{
			name:       "no cname",
			answers:    []dns.RR{test.A("example.com. 30 IN A 1.2.3.4")},
			wantTarget: "",
			wantIdx:    -1,
		},
		{
			name: "cname into internal.example.com",
			answers: []dns.RR{
				test.CNAME("app.external.net. 30 IN CNAME app.internal.example.com."),
			},
			wantTarget: "app.internal.example.com.",
			wantIdx:    0,
		},
		{
			name: "cname into apps.example.com",
			answers: []dns.RR{
				test.CNAME("registry.other.com. 30 IN CNAME registry.devops.apps.example.com."),
			},
			wantTarget: "registry.devops.apps.example.com.",
			wantIdx:    0,
		},
		{
			name: "cname not in zone",
			answers: []dns.RR{
				test.CNAME("foo.example.com. 30 IN CNAME bar.cloudfront.net."),
			},
			wantTarget: "",
			wantIdx:    -1,
		},
		{
			name: "multiple cnames, second is in zone",
			answers: []dns.RR{
				test.CNAME("a.example.com. 30 IN CNAME b.example.com."),
				test.CNAME("b.example.com. 30 IN CNAME c.corp.example.com."),
			},
			wantTarget: "c.corp.example.com.",
			wantIdx:    1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := &dns.Msg{Answer: tt.answers}
			target, idx := cr.findRetryTarget(msg)
			if target != tt.wantTarget {
				t.Errorf("target = %q, want %q", target, tt.wantTarget)
			}
			if idx != tt.wantIdx {
				t.Errorf("idx = %d, want %d", idx, tt.wantIdx)
			}
		})
	}
}

func TestSetup(t *testing.T) {
	tests := []struct {
		input     string
		shouldErr bool
	}{
		{"cnamefollow internal.example.com corp.example.com apps.example.com", false},
		{"cnamefollow internal.example.com", false},
		{"cnamefollow", true},
	}

	for _, tt := range tests {
		c := caddy.NewTestController("dns", tt.input)
		err := setup(c)
		if tt.shouldErr && err == nil {
			t.Errorf("expected error for %q", tt.input)
		}
		if !tt.shouldErr && err != nil {
			t.Errorf("unexpected error for %q: %v", tt.input, err)
		}
	}
}
