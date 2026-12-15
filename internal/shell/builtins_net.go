package shell

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

func init() {
	reg("curl", "curl [-sSLIikf] [-X METHOD] [-H hdr] [-d data] [-o file] [-O] [-u user:pw] URL", "Transfer data from or to a URL.", biCurl)
	regAlias([]string{"invoke-webrequest", "iwr", "invoke-restmethod", "irm"}, "curl")
	reg("wget", "wget [-qO file] [-c] URL...", "Download files.", biWget)
	reg("clone", "clone URL [dir]", "Clone a git repository (or download a zip/tarball).", biClone)
	reg("ping", "ping [-c count] [-W timeout] host", "Send ICMP echo requests (uses the system ping).", biPing)
	reg("ifconfig", "ifconfig [-a] [iface]", "Show network interfaces.", biIfconfig)
	regAlias([]string{"ip", "get-netipaddress"}, "ifconfig")
	reg("host", "host name", "DNS lookup.", biHost)
	regAlias([]string{"dig", "resolve-dnsname"}, "host")
	reg("hostname", "hostname [-f|-i]", "Show the host name.", func(c *Ctx, a []any) int {
		h, err := os.Hostname()
		if err != nil {
			return c.Errorf("%v", err)
		}
		for _, s := range strs(a) {
			if s == "-i" || s == "-I" {
				addrs, _ := net.LookupHost(h)
				c.Emit(strings.Join(addrs, " "))
				return 0
			}
		}
		c.Emit(h)
		return 0
	})
}

func biCurl(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-s,--silent -S,--show-error -L,--location -I,--head -i,--include -k,--insecure -f,--fail -X,--request= -H,--header= -d,--data=,--data-raw=,--data-binary= -o,--output= -O,--remote-name -u,--user= -A,--user-agent= -m,--max-time= -v,--verbose -# -e,--referer= --compressed -b,--cookie= -F,--form= -G,--get -T,--upload-file= -w,--write-out= -x,--proxy= --connect-timeout= -N -g -4 -6", false)
	if !ok {
		return 2
	}
	if len(o.Args) == 0 {
		return c.Errorf("no URL specified")
	}
	method := o.Val("X", "")
	var body io.Reader
	if o.HasVal("d") {
		data := strings.Join(o.V["d"], "&")
		if strings.HasPrefix(data, "@") {
			b, err := os.ReadFile(data[1:])
			if err != nil {
				return c.Errorf("%v", err)
			}
			data = string(b)
		}
		body = strings.NewReader(data)
		if method == "" {
			method = "POST"
		}
	}
	if o.HasVal("T") {
		f, err := os.Open(o.Val("T", ""))
		if err != nil {
			return c.Errorf("%v", err)
		}
		defer f.Close()
		body = f
		if method == "" {
			method = "PUT"
		}
	}
	if o.Has("I") {
		method = "HEAD"
	}
	if method == "" {
		method = "GET"
	}
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if o.Has("k") {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	client := &http.Client{Transport: tr}
	if !o.Has("L") {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	if o.HasVal("m") {
		if d, ok := parseDuration(o.Val("m", "")); ok {
			client.Timeout = d
		}
	}
	st := 0
	for _, raw := range o.Args {
		u := raw
		if !strings.Contains(u, "://") {
			u = "http://" + u
		}
		if o.Has("G") && body != nil {
			b, _ := io.ReadAll(body)
			sep := "?"
			if strings.Contains(u, "?") {
				sep = "&"
			}
			u += sep + string(b)
			body = nil
			method = "GET"
		}
		req, err := http.NewRequest(method, u, body)
		if err != nil {
			fmt.Fprintf(c.Err, "curl: (3) URL rejected: %v\n", err)
			st = 3
			continue
		}
		req.Header.Set("User-Agent", o.Val("A", "badcrab-curl/"+Version))
		if body != nil && o.HasVal("d") {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		for _, h := range o.V["H"] {
			if k, v, ok := strings.Cut(h, ":"); ok {
				req.Header.Set(strings.TrimSpace(k), strings.TrimSpace(v))
			}
		}
		if o.HasVal("u") {
			user, pw, _ := strings.Cut(o.Val("u", ""), ":")
			req.SetBasicAuth(user, pw)
		}
		if o.HasVal("e") {
			req.Header.Set("Referer", o.Val("e", ""))
		}
		if o.HasVal("b") {
			req.Header.Set("Cookie", o.Val("b", ""))
		}
		if o.Has("v") {
			fmt.Fprintf(c.Err, "> %s %s\n", method, req.URL.RequestURI())
			for k, v := range req.Header {
				fmt.Fprintf(c.Err, "> %s: %s\n", k, strings.Join(v, ", "))
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			if !o.Has("s") || o.Has("S") {
				fmt.Fprintf(c.Err, "curl: (6) %v\n", cleanNetErr(err))
			}
			st = 6
			continue
		}
		if o.Has("f") && resp.StatusCode >= 400 {
			fmt.Fprintf(c.Err, "curl: (22) The requested URL returned error: %d\n", resp.StatusCode)
			resp.Body.Close()
			st = 22
			continue
		}
		w := c.Writer()
		var out *os.File
		switch {
		case o.HasVal("o"):
			out, err = os.Create(o.Val("o", ""))
			if err != nil {
				resp.Body.Close()
				return c.Errorf("%v", err)
			}
			w = out
		case o.Has("O"):
			name := path.Base(req.URL.Path)
			if name == "" || name == "/" || name == "." {
				name = "index.html"
			}
			out, err = os.Create(name)
			if err != nil {
				resp.Body.Close()
				return c.Errorf("%v", err)
			}
			w = out
		}
		if o.Has("I") || o.Has("i") {
			fmt.Fprintf(c.Writer(), "%s %s\r\n", resp.Proto, resp.Status)
			var keys []string
			for k := range resp.Header {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(c.Writer(), "%s: %s\r\n", k, strings.Join(resp.Header[k], ", "))
			}
			fmt.Fprint(c.Writer(), "\r\n")
		}
		if !o.Has("I") {
			io.Copy(w, resp.Body)
		}
		resp.Body.Close()
		if out != nil {
			out.Close()
		}
		if o.HasVal("w") {
			s := strings.NewReplacer("%{http_code}", fmt.Sprint(resp.StatusCode), "%{content_type}", resp.Header.Get("Content-Type"), "\\n", "\n").Replace(o.Val("w", ""))
			fmt.Fprint(c.Writer(), s)
		}
	}
	return st
}

func cleanNetErr(err error) string {
	if ue, ok := err.(*url.Error); ok {
		return ue.Err.Error()
	}
	return err.Error()
}

func biWget(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-q,--quiet -O,--output-document= -P,--directory-prefix= -c,--continue --no-check-certificate -nv -U,--user-agent= -T,--timeout= -t,--tries= --header= -N -r -np -k", false)
	if !ok {
		return 2
	}
	if len(o.Args) == 0 {
		return c.Errorf("missing URL")
	}
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if o.Has("no-check-certificate") {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	client := &http.Client{Transport: tr}
	st := 0
	for _, u := range o.Args {
		if !strings.Contains(u, "://") {
			u = "http://" + u
		}
		req, _ := http.NewRequest("GET", u, nil)
		req.Header.Set("User-Agent", o.Val("U", "badcrab-wget/"+Version))
		resp, err := client.Do(req)
		if err != nil {
			fmt.Fprintf(c.Err, "wget: unable to resolve host or connect: %v\n", cleanNetErr(err))
			st = 4
			continue
		}
		if resp.StatusCode >= 400 {
			fmt.Fprintf(c.Err, "wget: %s: %s\n", u, resp.Status)
			resp.Body.Close()
			st = 8
			continue
		}
		name := o.Val("O", "")
		if name == "" {
			name = path.Base(resp.Request.URL.Path)
			if name == "" || name == "/" || name == "." {
				name = "index.html"
			}
			name = filepath.Join(o.Val("P", "."), name)
		}
		var w io.Writer
		var f *os.File
		if name == "-" {
			w = c.Writer()
		} else {
			f, err = os.Create(name)
			if err != nil {
				resp.Body.Close()
				return c.Errorf("%s: %s", name, errText(err))
			}
			w = f
		}
		n, _ := io.Copy(w, resp.Body)
		resp.Body.Close()
		if f != nil {
			f.Close()
			if !o.Has("q") {
				fmt.Fprintf(c.Err, "'%s' saved [%d]\n", name, n)
			}
		}
	}
	return st
}

func biClone(c *Ctx, a []any) int {
	o, ok := c.opts(a, "--depth= -b,--branch= -q,--quiet --recursive --shallow-submodules --single-branch -v", false)
	if !ok {
		return 2
	}
	if len(o.Args) == 0 {
		return c.Errorf("usage: clone <url> [directory]")
	}
	src := o.Args[0]
	if !strings.Contains(src, "://") && !strings.Contains(src, "@") && strings.Count(src, "/") == 1 && !strings.HasPrefix(src, ".") && !strings.HasPrefix(src, "/") {
		src = "https://github.com/" + src // owner/repo shorthand
	}
	if git, err := exec.LookPath("git"); err == nil {
		args := []any{"clone"}
		if o.HasVal("depth") {
			args = append(args, "--depth", o.Val("depth", ""))
		}
		if o.HasVal("b") {
			args = append(args, "--branch", o.Val("b", ""))
		}
		if o.Has("recursive") {
			args = append(args, "--recursive")
		}
		args = append(args, src)
		for _, x := range o.Args[1:] {
			args = append(args, x)
		}
		return c.Sh.spawn(c, git, strs(args))
	}
	// no git installed: fall back to downloading a GitHub archive zip
	u, err := url.Parse(src)
	if err != nil || !strings.Contains(u.Host, "github.com") {
		return c.Errorf("git is not installed and %s is not a GitHub URL", src)
	}
	repoPath := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
	branch := o.Val("b", "HEAD")
	zipURL := fmt.Sprintf("https://github.com/%s/archive/%s.zip", repoPath, branch)
	dest := path.Base(repoPath)
	if len(o.Args) > 1 {
		dest = o.Args[1]
	}
	c.Emitf("git not found; downloading %s ...", zipURL)
	resp, err := http.Get(zipURL)
	if err != nil {
		return c.Errorf("%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return c.Errorf("download failed: %s", resp.Status)
	}
	tmp, err := os.CreateTemp("", "badcrab-clone-*.zip")
	if err != nil {
		return c.Errorf("%v", err)
	}
	defer os.Remove(tmp.Name())
	io.Copy(tmp, resp.Body)
	tmp.Close()
	tmpDir, _ := os.MkdirTemp("", "badcrab-clone-")
	defer os.RemoveAll(tmpDir)
	if st := biUnzip(&Ctx{Sh: c.Sh, Fr: c.Fr, Name: "unzip", Out: discardSink{}, Err: c.Err}, []any{"-q", "-d", tmpDir, tmp.Name()}); st != 0 {
		return st
	}
	ents, _ := os.ReadDir(tmpDir)
	if len(ents) != 1 {
		return c.Errorf("unexpected archive layout")
	}
	if err := os.Rename(filepath.Join(tmpDir, ents[0].Name()), dest); err != nil {
		if err2 := copyTree(filepath.Join(tmpDir, ents[0].Name()), dest, &Opts{B: map[string]bool{}}, c); err2 != nil {
			return c.Errorf("%v", err2)
		}
	}
	c.Emitf("Cloned into '%s' (no git history)", dest)
	return 0
}

func biPing(c *Ctx, a []any) int {
	var args []string
	count := "4"
	host := ""
	for i := 0; i < len(a); i++ {
		s := ToStr(a[i])
		switch {
		case s == "-c" && i+1 < len(a):
			i++
			count = ToStr(a[i])
		case strings.HasPrefix(s, "-c") && len(s) > 2:
			count = s[2:]
		case s == "-W" || s == "-w" || s == "-i" || s == "-s" || s == "-t":
			if i+1 < len(a) {
				i++
				val := ToStr(a[i])
				if runtime.GOOS == "windows" && (s == "-W" || s == "-w") {
					args = append(args, "-w", fmt.Sprint(ToInt(val)*1000))
				} else if runtime.GOOS == "windows" && s == "-s" {
					args = append(args, "-l", val)
				} else if runtime.GOOS != "windows" {
					args = append(args, s, val)
				}
			}
		case strings.HasPrefix(s, "-"):
			if runtime.GOOS != "windows" {
				args = append(args, s)
			}
		default:
			host = s
		}
	}
	if host == "" {
		return c.Errorf("usage: ping [-c count] host")
	}
	bin, err := exec.LookPath("ping")
	if err != nil {
		// no system ping: fall back to TCP connect timings
		for i := 0; i < int(ToInt(count)); i++ {
			c.Sh.checkInterrupt()
			t0 := time.Now()
			conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, "80"), 3*time.Second)
			if err != nil {
				conn, err = net.DialTimeout("tcp", net.JoinHostPort(host, "443"), 3*time.Second)
			}
			if err != nil {
				c.Emitf("Request to %s failed: %v", host, cleanNetErr(err))
			} else {
				conn.Close()
				c.Emitf("Reply from %s: tcp connect time=%s", host, time.Since(t0).Round(time.Millisecond))
			}
			c.interruptibleSleep(time.Second)
		}
		return 0
	}
	if runtime.GOOS == "windows" {
		args = append([]string{"-n", count}, args...)
	} else {
		args = append([]string{"-c", count}, args...)
	}
	return c.Sh.spawn(c, bin, append(args, host))
}

func biIfconfig(c *Ctx, a []any) int {
	ifs, err := net.Interfaces()
	if err != nil {
		return c.Errorf("%v", err)
	}
	want := ""
	for _, s := range strs(a) {
		if !strings.HasPrefix(s, "-") && s != "addr" && s != "a" && s != "show" {
			want = s
		}
	}
	for _, ifc := range ifs {
		if want != "" && ifc.Name != want {
			continue
		}
		flags := strings.ReplaceAll(strings.ToUpper(ifc.Flags.String()), "|", ",")
		c.Emitf("%s: flags=<%s>  mtu %d", ifc.Name, flags, ifc.MTU)
		addrs, _ := ifc.Addrs()
		for _, ad := range addrs {
			ip, ipn, err := net.ParseCIDR(ad.String())
			if err != nil {
				continue
			}
			if ip.To4() != nil {
				c.Emitf("        inet %s  netmask %s", ip, net.IP(ipn.Mask))
			} else {
				c.Emitf("        inet6 %s  prefixlen %s", ip, strings.Split(ad.String(), "/")[1])
			}
		}
		if len(ifc.HardwareAddr) > 0 {
			c.Emitf("        ether %s", ifc.HardwareAddr)
		}
		c.Emit("")
	}
	return 0
}

func biHost(c *Ctx, a []any) int {
	o, _ := parseOpts(a, "-t= +short -a", false)
	var names []string
	short := false
	for _, s := range strs(a) {
		if s == "+short" {
			short = true
		} else if !strings.HasPrefix(s, "-") && !strings.HasPrefix(s, "@") && s != "A" && s != "MX" && s != "TXT" && s != "NS" && s != "AAAA" && s != "CNAME" {
			names = append(names, s)
		}
	}
	_ = o
	typ := "A"
	for _, s := range strs(a) {
		switch strings.ToUpper(s) {
		case "MX", "TXT", "NS", "AAAA", "CNAME":
			typ = strings.ToUpper(s)
		}
	}
	st := 0
	for _, n := range names {
		var results []string
		var err error
		switch typ {
		case "MX":
			var mx []*net.MX
			mx, err = net.LookupMX(n)
			for _, m := range mx {
				results = append(results, fmt.Sprintf("%d %s", m.Pref, m.Host))
			}
		case "TXT":
			results, err = net.LookupTXT(n)
		case "NS":
			var ns []*net.NS
			ns, err = net.LookupNS(n)
			for _, x := range ns {
				results = append(results, x.Host)
			}
		case "CNAME":
			var cn string
			cn, err = net.LookupCNAME(n)
			results = []string{cn}
		default:
			var ips []string
			ips, err = net.LookupHost(n)
			for _, ip := range ips {
				if (typ == "AAAA") == strings.Contains(ip, ":") {
					results = append(results, ip)
				}
			}
		}
		if err != nil {
			fmt.Fprintf(c.Err, "%s: %s: %v\n", c.Name, n, cleanNetErr(err))
			st = 1
			continue
		}
		for _, r := range results {
			if short {
				c.Emit(r)
			} else {
				c.Emitf("%s has %s record %s", n, typ, r)
			}
		}
	}
	return st
}
