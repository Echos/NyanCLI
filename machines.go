package main

// リモート (machine:/path) の接続先。設定の [[machines]] と、~/.ssh/config の Host (ワイルドカードを含まないもの) を使う。
// 認証・ポート・踏み台は ssh の設定に任せ、ここでは名前と接続先だけを持つ

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

type machineInfo struct {
	Label   string
	Target  string
	Enabled bool
}

// validSSHTarget は ssh に接続先として渡してよいか (- で始まるものは ssh のオプションとして読まれる)
func validSSHTarget(s string) bool {
	return s != "" && !strings.HasPrefix(s, "-") && !strings.ContainsAny(s, " \t\r\n")
}

// addMachine は同じ名前の接続先があれば置き換え、無ければ足す。target を省くと名前を接続先にする
func (c *AppConfig) addMachine(mc machineInfo) {
	mc.Label = strings.TrimSpace(mc.Label)
	mc.Target = strings.TrimSpace(mc.Target)
	if mc.Target == "" {
		mc.Target = mc.Label
	}
	if len(mc.Label) < 2 || strings.EqualFold(mc.Label, "local") || strings.ContainsAny(mc.Label, ":/\\ \t") || !validSSHTarget(mc.Target) {
		return
	}
	for i := range c.Machines {
		if strings.EqualFold(c.Machines[i].Label, mc.Label) {
			c.Machines[i] = mc
			return
		}
	}
	c.Machines = append(c.Machines, mc)
}

// configuredMachines は使える接続先の一覧。設定の [[machines]] を先に、~/.ssh/config の Host を後に並べる。
// 設定で enabled = false にした名前は、~/.ssh/config にあっても出さない
func configuredMachines(app *AppConfig) []machineInfo {
	var out []machineInfo
	seen := map[string]bool{}
	if app != nil {
		for _, mc := range app.Machines {
			seen[strings.ToLower(mc.Label)] = true
			if mc.Enabled {
				out = append(out, mc)
			}
		}
	}
	home, err := osHomeDir()
	if err != nil {
		return out
	}
	for _, h := range sshConfigHosts(filepath.Join(home, ".ssh", "config"), 0) {
		k := strings.ToLower(h)
		if seen[k] || len(h) < 2 || k == "local" || strings.ContainsAny(h, ":/\\") || !validSSHTarget(h) {
			continue
		}
		seen[k] = true
		out = append(out, machineInfo{Label: h, Target: h, Enabled: true})
	}
	return out
}

// sshConfigHosts は ssh の設定ファイルの Host の名前を並びどおりに返す (Include もたどる)。ほかの項目は使わない
func sshConfigHosts(file string, depth int) []string {
	if depth > 4 {
		return nil
	}
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(strings.Replace(sc.Text(), "=", " ", 1))
		if len(fields) < 2 {
			continue
		}
		switch strings.ToLower(fields[0]) {
		case "host":
			for _, h := range fields[1:] {
				h = strings.Trim(h, `"`)
				if h != "" && !strings.ContainsAny(h, "*?!") {
					out = append(out, h)
				}
			}
		case "include":
			for _, pat := range fields[1:] {
				pat = strings.Trim(pat, `"`)
				if strings.HasPrefix(pat, "~/") {
					if home, err := osHomeDir(); err == nil {
						pat = filepath.Join(home, pat[2:])
					}
				} else if !filepath.IsAbs(pat) {
					pat = filepath.Join(filepath.Dir(file), pat)
				}
				matches, _ := filepath.Glob(filepath.FromSlash(pat))
				for _, m := range matches {
					out = append(out, sshConfigHosts(m, depth+1)...)
				}
			}
		}
	}
	return out
}
