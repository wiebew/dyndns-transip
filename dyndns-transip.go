package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/transip/gotransip/v6"
	"github.com/transip/gotransip/v6/domain"
	"gopkg.in/yaml.v2"
)

type conf struct {
	Domain string `yaml:"domain"`
	// Server is the legacy single-server setting, still accepted for backwards compatibility.
	Server string `yaml:"server"`
	// Servers is the list of host names (e.g. home, vpn) that should point to this machine's public IP.
	Servers        []string `yaml:"servers"`
	PrivateKeyPath string   `yaml:"privatekeypath"`
	AccountName    string   `yaml:"accountname"`
	TimeToLive     int      `yaml:"timetolive"`
	LogFile        string   `yaml:"logfile"`
	RecordType     string   `yaml:"recordtype"`
}

type ipify struct {
	IP string `json:"ip"`
}

func loadConf(path string) (conf, error) {
	var c conf

	yamlFile, err := os.ReadFile(path)
	if err != nil {
		return c, fmt.Errorf("reading config %s: %w", path, err)
	}
	if err := yaml.Unmarshal(yamlFile, &c); err != nil {
		return c, fmt.Errorf("parsing config %s: %w", path, err)
	}

	c.Servers = serverList(c)
	if c.Domain == "" {
		return c, fmt.Errorf("config: domain is required")
	}
	if len(c.Servers) == 0 {
		return c, fmt.Errorf("config: set at least one entry in servers (or the legacy server field)")
	}
	if c.RecordType == "" {
		c.RecordType = "A"
	}
	if c.RecordType != "A" && c.RecordType != "AAAA" {
		return c, fmt.Errorf("config: recordtype must be A or AAAA, got %q", c.RecordType)
	}
	if c.TimeToLive <= 0 {
		c.TimeToLive = 300
	}
	return c, nil
}

// serverList merges the legacy `server` field and the `servers` list, dropping empty names and duplicates.
func serverList(c conf) []string {
	seen := map[string]bool{}
	var result []string
	for _, s := range append([]string{c.Server}, c.Servers...) {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		result = append(result, s)
	}
	return result
}

func getMyIP(recordType string) (string, error) {
	url := "https://api.ipify.org?format=json"
	if recordType == "AAAA" {
		url = "https://api6.ipify.org?format=json"
	}

	client := http.Client{Timeout: 15 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		return "", fmt.Errorf("asking ipify for public IP: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ipify returned HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return "", fmt.Errorf("reading ipify response: %w", err)
	}

	var result ipify
	if err := json.Unmarshal(data, &result); err != nil {
		return "", fmt.Errorf("parsing ipify response: %w", err)
	}

	// Never write garbage into DNS: make sure we really got an IP of the right family.
	ip := net.ParseIP(result.IP)
	if ip == nil {
		return "", fmt.Errorf("ipify returned an invalid IP %q", result.IP)
	}
	if (recordType == "A") != (ip.To4() != nil) {
		return "", fmt.Errorf("ipify returned %s, which does not fit record type %s", result.IP, recordType)
	}
	return result.IP, nil
}

func isCorrectDNSValue(entry *domain.DNSEntry, ip string, ttl int) bool {
	return entry.Content == ip && entry.Expire == ttl
}

func findDNSEntryForServer(dnsEntries []domain.DNSEntry, serverName string, recordType string) *domain.DNSEntry {
	for idx := range dnsEntries {
		if dnsEntries[idx].Name == serverName && dnsEntries[idx].Type == recordType {
			return &dnsEntries[idx]
		}
	}
	return nil
}

// reconcileEntries makes sure every server has a record with the given IP and TTL.
// It returns the (possibly extended) entry list and whether anything changed.
func reconcileEntries(dnsEntries []domain.DNSEntry, servers []string, recordType, ip string, ttl int, domainName string) ([]domain.DNSEntry, bool) {
	changed := false

	for _, server := range servers {
		entry := findDNSEntryForServer(dnsEntries, server, recordType)

		switch {
		case entry == nil:
			dnsEntries = append(dnsEntries, domain.DNSEntry{Name: server, Expire: ttl, Type: recordType, Content: ip})
			log.Printf("%s.%s: not found, adding %s record %s (TTL %d)\n", server, domainName, recordType, ip, ttl)
			changed = true
		case !isCorrectDNSValue(entry, ip, ttl):
			log.Printf("%s.%s: changing %s (TTL %d) to %s (TTL %d)\n", server, domainName, entry.Content, entry.Expire, ip, ttl)
			entry.Content = ip
			entry.Expire = ttl
			changed = true
		default:
			log.Printf("%s.%s: correct with IP %s, nothing to change\n", server, domainName, ip)
		}
	}
	return dnsEntries, changed
}

func main() {
	configPath := flag.String("config", "./config.yaml", "path to config.yaml file")
	dryRun := flag.Bool("dry-run", false, "show what would change without updating DNS")
	flag.Parse()

	log.SetOutput(os.Stdout)

	cfg, err := loadConf(*configPath)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Check on Account: %s, Domain: %s, Servers: %v, RecordType: %s\n", cfg.AccountName, cfg.Domain, cfg.Servers, cfg.RecordType)

	myIP, err := getMyIP(cfg.RecordType)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("My IP Address: %s\n", myIP)

	transipAPI, err := gotransip.NewClient(gotransip.ClientConfiguration{
		AccountName:    cfg.AccountName,
		PrivateKeyPath: cfg.PrivateKeyPath,
	})
	if err != nil {
		log.Fatal(err)
	}
	myDomain := domain.Repository{Client: transipAPI}

	dnsEntries, err := myDomain.GetDNSEntries(cfg.Domain)
	if err != nil {
		log.Fatal(err)
	}

	dnsEntries, changed := reconcileEntries(dnsEntries, cfg.Servers, cfg.RecordType, myIP, cfg.TimeToLive, cfg.Domain)
	if !changed {
		log.Println("All DNS entries are correct, nothing will be changed")
		return
	}
	if *dryRun {
		log.Println("Dry run: DNS not updated")
		return
	}

	// One API call for all servers, so the zone is never left half-updated.
	if err := myDomain.ReplaceDNSEntries(cfg.Domain, dnsEntries); err != nil {
		log.Fatal(err)
	}
	log.Printf("DNS for %s updated\n", cfg.Domain)
}
