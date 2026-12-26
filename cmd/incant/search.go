package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// releaseAPI is the GitHub API's releases by tag, of which models are in
// releaseTags.
const releaseAPI = "https://api.github.com/repos/k2-fsa/sherpa-onnx/releases/tags/"

var releaseTags = []string{"asr-models", "kws-models"}

// asset is a file of a release.
type asset struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// index is the releases' assets, as cached.
type index struct {
	Fetched time.Time `json:"fetched"`
	Assets  []asset   `json:"assets"`
}

// npuBuild matches the archives built for an NPU, which cannot load
// here: Rockchip's are named by their chip, rk3588 say.
var npuBuild = regexp.MustCompile(`rknn|rk3\d|ascend|qnn|axera`)

// guess is the mode a release file's name suggests, leaning towards
// showing it: "" for a file that cannot load, "?" for none.
func guess(file string) string {
	if file == vadName {
		return "vad"
	}
	name, ok := strings.CutSuffix(strings.ToLower(file), ".tar.bz2")
	if !ok || npuBuild.MatchString(name) {
		return ""
	}
	streaming := strings.Contains(name, "streaming") && !strings.Contains(name, "non-streaming")
	transducer := strings.Contains(name, "transducer")
	switch {
	case releaseOf(name) == "kws-models":
		return "kws"
	case strings.Contains(name, "ctc") && !transducer:
		switch { // only NeMo's run, and of those not GigaAM's
		case !strings.Contains(name, "nemo") || strings.Contains(name, "giga-am"):
			return "?"
		case streaming:
			return "ctc"
		}
		return "offline"
	case streaming && strings.Contains(name, "zipformer"):
		return "hotwords"
	case transducer, strings.Contains(name, "parakeet"),
		!streaming && strings.Contains(name, "zipformer"):
		return "dictation"
	}
	return "?"
}

func (m modelIO) search(args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	all := fs.Bool("all", false, "also list the archives whose name suggests no mode")
	refresh := fs.Bool("refresh", false, "fetch the releases' index again, though the cached one is under a day old")
	mirror := fs.String("mirror", "", "read the index from this URL or directory's assets.json instead of GitHub's API")
	query, err := m.flags(fs, args, "incant model search [-all] [-refresh] [query]")
	if err != nil {
		return err
	}
	idx, err := m.index(source(*mirror), *refresh)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, models := range installedModels() {
		for _, md := range models {
			have[md.name] = true
		}
	}
	hidden := 0
	for _, a := range idx.Assets {
		g := guess(a.Name)
		name := strings.TrimSuffix(a.Name, ".tar.bz2")
		if g == "" || !strings.Contains(strings.ToLower(name), strings.ToLower(query)) {
			continue
		}
		if g == "?" && !*all {
			hidden++
			continue
		}
		mark := " "
		if have[name] {
			mark = "*"
		}
		note := ""
		if slices.Contains(checked, name) {
			note = "  checked"
		}
		fmt.Fprintf(m.out, "%s %-78s %-9s %8s%s\n", mark, name, g, mb(a.Size), note)
	}
	if hidden > 0 {
		fmt.Fprintf(m.out, "%d more whose name suggests no mode: incant model search -all\n", hidden)
	}
	fmt.Fprintf(m.out, "* installed. Modes are guessed from names: only the models marked checked are known to run.\nIndex of %s; add one with incant model add <name>\n", idx.Fetched.Local().Format("2006-01-02 15:04"))
	return nil
}

// index is the releases' assets: the cache when under a day old, else
// fetched, else the cache however old.
func (m modelIO) index(src source, refresh bool) (index, error) {
	var cached index
	p := ""
	if d, err := cacheDir(); err == nil {
		p = filepath.Join(d, "models.json")
		if data, err := os.ReadFile(p); err == nil {
			json.Unmarshal(data, &cached)
		}
	}
	if !refresh && len(cached.Assets) > 0 && time.Since(cached.Fetched) < 24*time.Hour {
		return cached, nil
	}
	fresh, err := fetchIndex(src)
	if err != nil {
		if len(cached.Assets) > 0 {
			fmt.Fprintf(m.err, "incant model search: %v; using the index of %s\n", err, cached.Fetched.Local().Format("2006-01-02"))
			return cached, nil
		}
		return index{}, err
	}
	if p != "" {
		if data, err := json.Marshal(fresh); err == nil && os.MkdirAll(filepath.Dir(p), 0o700) == nil {
			os.WriteFile(p, data, 0o600)
		}
	}
	return fresh, nil
}

// fetchIndex reads the releases' assets, 100 a page, or a mirror's
// assets.json.
func fetchIndex(src source) (index, error) {
	idx := index{Fetched: time.Now()}
	if src != "" {
		r, _, err := src.open("", "assets.json")
		if err != nil {
			return idx, err
		}
		defer r.Close()
		return idx, json.NewDecoder(r).Decode(&idx.Assets)
	}
	for _, tag := range releaseTags {
		var release struct {
			AssetsURL string `json:"assets_url"`
		}
		if err := getJSON(releaseAPI+tag, &release); err != nil {
			return idx, err
		}
		for page := 1; ; page++ {
			var assets []asset
			if err := getJSON(fmt.Sprintf("%s?per_page=100&page=%d", release.AssetsURL, page), &assets); err != nil {
				return idx, err
			}
			idx.Assets = append(idx.Assets, assets...)
			if len(assets) < 100 {
				break
			}
		}
	}
	return idx, nil
}

func getJSON(url string, v any) error {
	resp, err := httpGet(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(v)
}
