package manager

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type Package struct {
	Name        string
	PackageBase string // AUR: names the git repo, shared by split packages
	Version     string
	OldVersion  string // installed version, set for pending updates
	Description string
	IsAUR       bool
	IsInstalled bool
	IsOrphan    bool // installed as a dependency but no longer required
	Votes       int

	URL          string
	Maintainer   string
	LastModified int64
	OutOfDate    int64 // AUR: when the package was flagged out of date, 0 if not

	Detailed       bool
	Architecture   string
	Licenses       []string
	Groups         []string
	Provides       []string
	Depends        []string
	OptDepends     []string
	RequiredBy     []string
	Conflicts      []string
	Replaces       []string
	Packager       string
	BuildDate      int64
	InstallDate    int64
	InstallReason  string
	ValidatedBy    string
	DownloadSize   string
	InstalledSize  string
	Popularity     float64
	FirstSubmitted int64
	Keywords       []string
	MakeDepends    []string
	CheckDepends   []string
	PKGBUILD       string
}

var httpClient = &http.Client{
	Timeout: 15 * time.Second,
}

var (
	searchCache     = make(map[string][]Package)
	searchCacheMu   sync.RWMutex
	detailsCache    = make(map[string]Package)
	detailsCacheMu  sync.RWMutex
	pkgbuildCache   = make(map[string]string)
	pkgbuildCacheMu sync.RWMutex
)

func SearchContext(ctx context.Context, query string) ([]Package, error) {
	searchCacheMu.RLock()
	cached, found := searchCache[query]
	searchCacheMu.RUnlock()
	if found {
		resultsCopy := make([]Package, len(cached))
		copy(resultsCopy, cached)
		checkInstalledStatus(resultsCopy)
		return resultsCopy, nil
	}

	var results []Package
	var aurErr error
	var mu sync.Mutex
	var wg sync.WaitGroup

	// Search Local Repos (pacman)
	wg.Go(func() {
		select {
		case <-ctx.Done():
			return
		default:
		}

		// pacman treats the query as a regex; escape it so input such as
		// "gtk+" or "(" is matched literally instead of failing.
		cmd := exec.CommandContext(ctx, "pacman", "-Ss", "--", regexp.QuoteMeta(query))
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		out, err := cmd.Output()
		if err != nil && ctx.Err() != nil {
			return
		}
		localPkgs := parsePacmanOutput(string(out), query)

		mu.Lock()
		results = append(results, localPkgs...)
		mu.Unlock()
	})

	// Search AUR (RPC API)
	wg.Go(func() {
		select {
		case <-ctx.Done():
			return
		default:
		}

		aurPkgs, err := searchAURContext(ctx, query)
		mu.Lock()
		if err != nil {
			aurErr = err
		} else {
			results = append(results, aurPkgs...)
		}
		mu.Unlock()
	})

	wg.Wait()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if len(results) > 0 {
		checkInstalledStatus(results)
	}

	sortPackages(results, query)

	// Return partial (official-only) results on AUR failure, but don't cache
	// them so the next search retries the AUR.
	if aurErr != nil {
		return results, aurErr
	}

	searchCacheMu.Lock()
	searchCache[query] = results
	searchCacheMu.Unlock()

	return results, nil
}

func GetPackageDetails(p *Package) error {
	// pacman -Si and -Qi report different data, so cache them separately.
	key := "sync/" + p.Name
	if p.IsAUR {
		key = "aur/" + p.Name
	} else if p.IsInstalled {
		key = "local/" + p.Name
	}

	detailsCacheMu.RLock()
	cached, found := detailsCache[key]
	detailsCacheMu.RUnlock()
	if found {
		installed, orphan, pkgbuild := p.IsInstalled, p.IsOrphan, p.PKGBUILD
		*p = cached
		p.IsInstalled, p.IsOrphan, p.PKGBUILD = installed, orphan, pkgbuild
		return nil
	}

	// Start from the search summary only, so a refetch does not append to
	// detail lists left over from a previous fetch.
	*p = Package{
		Name:         p.Name,
		PackageBase:  p.PackageBase,
		Version:      p.Version,
		Description:  p.Description,
		IsAUR:        p.IsAUR,
		IsInstalled:  p.IsInstalled,
		IsOrphan:     p.IsOrphan,
		Votes:        p.Votes,
		URL:          p.URL,
		Maintainer:   p.Maintainer,
		LastModified: p.LastModified,
		OutOfDate:    p.OutOfDate,
		PKGBUILD:     p.PKGBUILD,
	}

	var err error
	if p.IsAUR {
		err = getAURDetails(p)
	} else {
		flag := "-Si"
		if p.IsInstalled {
			flag = "-Qi"
		}
		err = getPacmanDetails(p, flag)
	}

	if err == nil {
		detailsCacheMu.Lock()
		detailsCache[key] = *p
		detailsCacheMu.Unlock()
	}
	return err
}

// GetPKGBUILD fetches the PKGBUILD of an AUR package. AUR branches are named
// after the package base, so a branch named after a split package may be
// missing or hold a different PKGBUILD.
func GetPKGBUILD(p Package) (string, error) {
	if p.PackageBase == "" {
		// Installed packages have no AUR data until their details load.
		if err := GetPackageDetails(&p); err != nil {
			return "", err
		}
		if p.PackageBase == "" {
			return "", fmt.Errorf("no package base found for %s", p.Name)
		}
	}

	pkgbuildCacheMu.RLock()
	cached, found := pkgbuildCache[p.PackageBase]
	pkgbuildCacheMu.RUnlock()
	if found {
		return cached, nil
	}

	urlStr := fmt.Sprintf("https://aur.archlinux.org/cgit/aur.git/plain/PKGBUILD?h=%s", url.QueryEscape(p.PackageBase))
	resp, err := httpClient.Get(urlStr)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("failed to fetch PKGBUILD: %s", resp.Status)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	result := string(body)
	pkgbuildCacheMu.Lock()
	pkgbuildCache[p.PackageBase] = result
	pkgbuildCacheMu.Unlock()

	return result, nil
}

func getAURDetails(p *Package) error {
	urlStr := fmt.Sprintf("https://aur.archlinux.org/rpc/?v=5&type=info&arg[]=%s", url.QueryEscape(p.Name))
	resp, err := httpClient.Get(urlStr)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("AUR request failed: %s", resp.Status)
	}

	type aurInfo struct {
		Name           string   `json:"Name"`
		PackageBase    string   `json:"PackageBase"`
		Keywords       []string `json:"Keywords"`
		License        []string `json:"License"`
		Depends        []string `json:"Depends"`
		MakeDepends    []string `json:"MakeDepends"`
		OptDepends     []string `json:"OptDepends"`
		CheckDepends   []string `json:"CheckDepends"`
		Conflicts      []string `json:"Conflicts"`
		Provides       []string `json:"Provides"`
		Replaces       []string `json:"Replaces"`
		Groups         []string `json:"Groups"`
		NumVotes       int      `json:"NumVotes"`
		Popularity     float64  `json:"Popularity"`
		FirstSubmitted int64    `json:"FirstSubmitted"`
		LastModified   int64    `json:"LastModified"`
		OutOfDate      int64    `json:"OutOfDate"`
		Maintainer     string   `json:"Maintainer"`
		URL            string   `json:"URL"`
		Description    string   `json:"Description"`
		Version        string   `json:"Version"`
	}
	type response struct {
		Error   string    `json:"error"`
		Results []aurInfo `json:"results"`
	}

	var data response
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return err
	}
	if data.Error != "" {
		return fmt.Errorf("AUR: %s", data.Error)
	}

	if len(data.Results) == 0 {
		return fmt.Errorf("no info found for %s", p.Name)
	}

	info := data.Results[0]
	p.PackageBase = info.PackageBase
	p.Keywords = info.Keywords
	p.Licenses = info.License
	p.Depends = info.Depends
	p.MakeDepends = info.MakeDepends
	p.CheckDepends = info.CheckDepends
	p.OptDepends = info.OptDepends
	p.Conflicts = info.Conflicts
	p.Provides = info.Provides
	p.Replaces = info.Replaces
	p.Groups = info.Groups
	p.Votes = info.NumVotes
	p.Popularity = info.Popularity
	p.FirstSubmitted = info.FirstSubmitted
	p.LastModified = info.LastModified
	p.OutOfDate = info.OutOfDate
	p.Maintainer = info.Maintainer
	p.URL = info.URL
	p.Description = info.Description
	p.Version = info.Version

	p.Detailed = true
	return nil
}

func getPacmanDetails(p *Package, flag string) error {
	cmd := exec.Command("pacman", flag, "--", p.Name)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return err
	}

	parsePacmanInfo(string(out), p)
	return nil
}

// parsePacmanInfo fills p from one package block of `pacman -Si/-Qi` output.
func parsePacmanInfo(out string, p *Package) {
	lines := strings.Split(out, "\n")
	var lastKey string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}

		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			val := strings.TrimSpace(line)
			if val == "" || val == "None" {
				continue
			}
			switch lastKey {
			case "Optional Deps":
				p.OptDepends = append(p.OptDepends, val)
			case "Depends On":
				p.Depends = append(p.Depends, strings.Fields(val)...)
			case "Required By":
				p.RequiredBy = append(p.RequiredBy, strings.Fields(val)...)
			case "Conflicts With":
				p.Conflicts = append(p.Conflicts, strings.Fields(val)...)
			case "Provides":
				p.Provides = append(p.Provides, strings.Fields(val)...)
			case "Replaces":
				p.Replaces = append(p.Replaces, strings.Fields(val)...)
			case "Groups":
				p.Groups = append(p.Groups, strings.Fields(val)...)
			case "Licenses":
				p.Licenses = append(p.Licenses, strings.Fields(val)...)
			}
			continue
		}

		if !strings.Contains(line, ":") {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		lastKey = key
		if val == "None" || val == "" {
			continue
		}

		switch key {
		case "Architecture":
			p.Architecture = val
		case "URL":
			p.URL = val
		case "Licenses":
			p.Licenses = strings.Fields(val)
		case "Groups":
			p.Groups = strings.Fields(val)
		case "Provides":
			p.Provides = strings.Fields(val)
		case "Depends On":
			p.Depends = strings.Fields(val)
		case "Optional Deps":
			p.OptDepends = append(p.OptDepends, val)
		case "Required By":
			p.RequiredBy = strings.Fields(val)
		case "Conflicts With":
			p.Conflicts = strings.Fields(val)
		case "Replaces":
			p.Replaces = strings.Fields(val)
		case "Download Size":
			p.DownloadSize = val
		case "Installed Size":
			p.InstalledSize = val
		case "Packager":
			p.Packager = val
		case "Build Date":
			formats := []string{
				time.ANSIC,
				"Mon 02 Jan 2006 03:04:05 PM MST",
				"2006-01-02 15:04:05",
				time.RFC1123,
			}
			for _, f := range formats {
				if t, err := time.Parse(f, val); err == nil {
					p.BuildDate = t.Unix()
					break
				}
			}
		case "Install Date":
			formats := []string{
				time.ANSIC,
				"Mon 02 Jan 2006 03:04:05 PM MST",
				"2006-01-02 15:04:05",
				time.RFC1123,
			}
			for _, f := range formats {
				if t, err := time.Parse(f, val); err == nil {
					p.InstallDate = t.Unix()
					break
				}
			}
		case "Install Reason":
			p.InstallReason = val
		case "Validated By":
			p.ValidatedBy = val
		case "Name":
			p.Name = val
		case "Version":
			p.Version = val
		case "Description":
			p.Description = val
		}
	}
	p.Detailed = true
}

func sortPackages(pkgs []Package, query string) {
	query = strings.ToLower(query)
	sort.SliceStable(pkgs, func(i, j int) bool {
		p1 := pkgs[i]
		p2 := pkgs[j]
		if p1.Name == query && p2.Name != query {
			return true
		}
		if p2.Name == query && p1.Name != query {
			return false
		}
		if !p1.IsAUR && p2.IsAUR {
			return true
		}
		if p1.IsAUR && !p2.IsAUR {
			return false
		}
		if p1.IsAUR && p2.IsAUR {
			if p1.Votes != p2.Votes {
				return p1.Votes > p2.Votes
			}
		}
		if len(p1.Name) != len(p2.Name) {
			return len(p1.Name) < len(p2.Name)
		}
		return p1.Name < p2.Name
	})
}

func searchAURContext(ctx context.Context, query string) ([]Package, error) {
	urlStr := fmt.Sprintf("https://aur.archlinux.org/rpc/?v=5&type=search&by=name&arg=%s", url.QueryEscape(query))
	req, err := http.NewRequestWithContext(ctx, "GET", urlStr, nil)
	if err != nil {
		return nil, err
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("AUR request failed: %s", resp.Status)
	}

	type aurResult struct {
		Name         string `json:"Name"`
		PackageBase  string `json:"PackageBase"`
		Version      string `json:"Version"`
		Description  string `json:"Description"`
		NumVotes     int    `json:"NumVotes"`
		URL          string `json:"URL"`
		Maintainer   string `json:"Maintainer"`
		LastModified int64  `json:"LastModified"`
		OutOfDate    int64  `json:"OutOfDate"`
	}
	type response struct {
		Error   string      `json:"error"`
		Results []aurResult `json:"results"`
	}

	var data response
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	if data.Error != "" {
		return nil, fmt.Errorf("AUR: %s", data.Error)
	}

	var pkgs []Package
	for _, r := range data.Results {
		pkgs = append(pkgs, Package{
			Name:         r.Name,
			PackageBase:  r.PackageBase,
			Version:      r.Version,
			Description:  r.Description,
			IsAUR:        true,
			Votes:        r.NumVotes,
			URL:          r.URL,
			Maintainer:   r.Maintainer,
			LastModified: r.LastModified,
			OutOfDate:    r.OutOfDate,
		})
	}
	return pkgs, nil
}

func parsePacmanOutput(raw string, query string) []Package {
	var pkgs []Package
	lines := strings.Split(raw, "\n")
	lowQuery := strings.ToLower(query)

	for i := 0; i < len(lines)-1; i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if strings.Contains(line, "/") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				nameSplit := strings.Split(parts[0], "/")
				if len(nameSplit) < 2 {
					continue
				}

				name := nameSplit[1]
				if !strings.Contains(strings.ToLower(name), lowQuery) {
					if i+1 < len(lines) {
						i++
					}
					continue
				}

				ver := parts[1]
				desc := ""
				if i+1 < len(lines) {
					desc = strings.TrimSpace(lines[i+1])
					i++
				}

				pkgs = append(pkgs, Package{
					Name:        name,
					Version:     ver,
					Description: desc,
					IsAUR:       false,
					Maintainer:  "Arch Linux",
				})
			}
		}
	}
	return pkgs
}

var (
	installedCache map[string]bool
	orphanCache    map[string]bool
	cacheMu        sync.RWMutex
)

func RefreshInstalledCache() {
	out, err := exec.Command("pacman", "-Qq").Output()
	if err != nil {
		return
	}
	newCache := make(map[string]bool)
	for line := range strings.SplitSeq(string(out), "\n") {
		if line != "" {
			newCache[line] = true
		}
	}
	orphans := pacmanNameSet("-Qdtq")

	cacheMu.Lock()
	installedCache = newCache
	orphanCache = orphans
	cacheMu.Unlock()
}

func GetOrphanCache() map[string]bool {
	cacheMu.RLock()
	defer cacheMu.RUnlock()
	return maps.Clone(orphanCache)
}

func GetInstalledCache() map[string]bool {
	cacheMu.RLock()
	defer cacheMu.RUnlock()
	copy := make(map[string]bool)
	maps.Copy(copy, installedCache)
	return copy
}

func checkInstalledStatus(pkgs []Package) {
	cacheMu.RLock()
	empty := installedCache == nil
	cacheMu.RUnlock()
	if empty {
		RefreshInstalledCache()
	}

	cacheMu.RLock()
	defer cacheMu.RUnlock()
	for i := range pkgs {
		pkgs[i].IsInstalled = installedCache[pkgs[i].Name]
		pkgs[i].IsOrphan = orphanCache[pkgs[i].Name]
	}
}

// InvalidateCaches drops cached search results and package details, which go
// stale once packages are installed, removed or upgraded.
func InvalidateCaches() {
	searchCacheMu.Lock()
	clear(searchCache)
	searchCacheMu.Unlock()

	detailsCacheMu.Lock()
	clear(detailsCache)
	detailsCacheMu.Unlock()
}
