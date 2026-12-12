package main

import (
	"reflect"
	"testing"

	"github.com/transip/gotransip/v6/domain"
)

func TestServerListMergesLegacyAndList(t *testing.T) {
	got := serverList(conf{Server: "home", Servers: []string{"vpn", "home", ""}})
	want := []string{"home", "vpn"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestReconcileUpdatesAddsAndKeeps(t *testing.T) {
	entries := []domain.DNSEntry{
		{Name: "home", Type: "A", Content: "1.1.1.1", Expire: 300},
		{Name: "vpn", Type: "A", Content: "2.2.2.2", Expire: 300},
		{Name: "@", Type: "MX", Content: "mail.example.org.", Expire: 3600},
	}

	got, changed := reconcileEntries(entries, []string{"home", "vpn", "new"}, "A", "2.2.2.2", 300, "example.org")
	if !changed {
		t.Fatal("expected a change")
	}
	if got[0].Content != "2.2.2.2" {
		t.Errorf("home not updated: %+v", got[0])
	}
	if got[2].Content != "mail.example.org." {
		t.Errorf("unrelated record touched: %+v", got[2])
	}
	if len(got) != 4 || got[3].Name != "new" || got[3].Content != "2.2.2.2" {
		t.Errorf("new record not added: %+v", got)
	}
}

func TestReconcileNoChange(t *testing.T) {
	entries := []domain.DNSEntry{
		{Name: "home", Type: "A", Content: "2.2.2.2", Expire: 300},
		{Name: "vpn", Type: "A", Content: "2.2.2.2", Expire: 300},
	}
	if _, changed := reconcileEntries(entries, []string{"home", "vpn"}, "A", "2.2.2.2", 300, "example.org"); changed {
		t.Fatal("expected no change")
	}
}
