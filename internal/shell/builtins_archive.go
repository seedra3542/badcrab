package shell

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/bzip2"
	"compress/gzip"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func init() {
	reg("tar", "tar -c|-x|-t [-z] [-v] -f ARCHIVE [-C dir] [files...]", "Create, extract or list tar archives.", biTar)
	reg("gzip", "gzip [-dkcf1-9] file...", "Compress files.", func(c *Ctx, a []any) int { return biGzip(c, a, false) })
	reg("gunzip", "gunzip [-kcf] file...", "Decompress gzip files.", func(c *Ctx, a []any) int { return biGzip(c, a, true) })
	reg("zcat", "zcat file...", "Print gzip-compressed files.", func(c *Ctx, a []any) int {
		return biGzip(c, append([]any{"-dc"}, a...), true)
	})
	reg("zip", "zip [-r] archive.zip files...", "Package files into a zip archive.", biZip)
	reg("unzip", "unzip [-l] [-o] [-d dir] archive.zip", "Extract a zip archive.", biUnzip)
	hashCmd := func(name string, newH func() hash.Hash) {
		reg(name, name+" [-c] [file...]", "Compute "+name+" checksums.", func(c *Ctx, a []any) int { return biHash(c, a, newH) })
	}
	hashCmd("md5sum", md5.New)
	hashCmd("sha1sum", sha1.New)
	hashCmd("sha256sum", sha256.New)
	hashCmd("sha512sum", sha512.New)
	hashCmd("sha224sum", sha256.New224)
	hashCmd("sha384sum", sha512.New384)
	reg("cksum", "cksum file...", "CRC checksum.", func(c *Ctx, a []any) int {
		o, _ := parseOpts(a, "", false)
		for _, f := range o.Args {
			data, err := os.ReadFile(f)
			if err != nil {
				c.Errorf("%s: %s", f, errText(err))
				continue
			}
			c.Emitf("%d %d %s", crc32.ChecksumIEEE(data), len(data), f)
		}
		return 0
	})
	reg("get-filehash", "get-filehash [-Algorithm SHA256] path", "Hash a file (Get-FileHash).", func(c *Ctx, a []any) int {
		alg := "sha256"
		var files []string
		for i := 0; i < len(a); i++ {
			s := ToStr(a[i])
			if strings.EqualFold(s, "-algorithm") && i+1 < len(a) {
				i++
				alg = strings.ToLower(ToStr(a[i]))
			} else if !strings.HasPrefix(s, "-") {
				files = append(files, s)
			}
		}
		for _, f := range files {
			var h hash.Hash
			switch alg {
			case "md5":
				h = md5.New()
			case "sha1":
				h = sha1.New()
			case "sha512":
				h = sha512.New()
			default:
				h = sha256.New()
			}
			fh, err := os.Open(f)
			if err != nil {
				return c.Errorf("%s: %s", f, errText(err))
			}
			io.Copy(h, fh)
			fh.Close()
			c.Emit(Rec("Algorithm", strings.ToUpper(alg), "Hash", strings.ToUpper(hex.EncodeToString(h.Sum(nil))), "Path", f))
		}
		return 0
	})
	reg("base64", "base64 [-d] [-w N] [file]", "Base64 encode or decode.", func(c *Ctx, a []any) int {
		o, ok := c.opts(a, "-d,--decode -D -w,--wrap= -i,--ignore-garbage", false)
		if !ok {
			return 2
		}
		var data []byte
		if len(o.Args) > 0 {
			var err error
			data, err = os.ReadFile(o.Args[0])
			if err != nil {
				return c.Errorf("%s: %s", o.Args[0], errText(err))
			}
		} else {
			lines := c.Lines()
			data = []byte(strings.Join(lines, "\n"))
			if len(lines) > 0 {
				data = append(data, '\n')
			}
		}
		if o.Has("d") || o.Has("D") {
			s := strings.Join(strings.Fields(string(data)), "")
			out, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				out, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
			}
			if err != nil {
				return c.Errorf("invalid input")
			}
			c.Writer().Write(out)
			return 0
		}
		enc := base64.StdEncoding.EncodeToString(data)
		w := 76
		if o.HasVal("w") {
			fmt.Sscan(o.Val("w", "76"), &w)
		}
		if w == 0 {
			c.Emit(enc)
			return 0
		}
		for len(enc) > 0 {
			n := min(w, len(enc))
			c.Emit(enc[:n])
			enc = enc[n:]
		}
		return 0
	})
	reg("xxd", "xxd [-r] [-p] [-l N] [file]", "Make a hex dump.", biXxd)
	regAlias([]string{"hexdump", "od"}, "xxd")
}

func biHash(c *Ctx, a []any, newH func() hash.Hash) int {
	o, ok := c.opts(a, "-c,--check -b -t --tag -q,--quiet --status", false)
	if !ok {
		return 2
	}
	sum := func(r io.Reader) string {
		h := newH()
		io.Copy(h, r)
		return hex.EncodeToString(h.Sum(nil))
	}
	if o.Has("c") {
		st := 0
		for _, f := range o.Args {
			data, err := os.ReadFile(f)
			if err != nil {
				return c.Errorf("%s: %s", f, errText(err))
			}
			for _, l := range splitLines(string(data)) {
				parts := strings.SplitN(l, " ", 2)
				if len(parts) != 2 {
					continue
				}
				name := strings.TrimLeft(parts[1], " *")
				fh, err := os.Open(name)
				if err != nil {
					c.Emitf("%s: FAILED open or read", name)
					st = 1
					continue
				}
				if sum(fh) == parts[0] {
					c.Emitf("%s: OK", name)
				} else {
					c.Emitf("%s: FAILED", name)
					st = 1
				}
				fh.Close()
			}
		}
		return st
	}
	if len(o.Args) == 0 {
		text := strings.Join(c.Lines(), "\n")
		if c.HasIn || text != "" {
			text += "\n"
		}
		c.Emitf("%s  -", sum(strings.NewReader(text)))
		return 0
	}
	st := 0
	for _, f := range o.Args {
		fh, err := os.Open(f)
		if err != nil {
			fmt.Fprintf(c.Err, "%s: %s: %s\n", c.Name, f, errText(err))
			st = 1
			continue
		}
		c.Emitf("%s  %s", sum(fh), f)
		fh.Close()
	}
	return st
}

func biXxd(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-r -p -l,--len= -C -c= -g= -s= -v -A -t -x", false)
	if !ok {
		return 2
	}
	var data []byte
	if len(o.Args) > 0 {
		var err error
		if data, err = os.ReadFile(o.Args[0]); err != nil {
			return c.Errorf("%s: %s", o.Args[0], errText(err))
		}
	} else {
		data = []byte(strings.Join(c.Lines(), "\n") + "\n")
	}
	if o.Has("r") {
		s := strings.Join(strings.Fields(string(data)), "")
		if o.Has("p") {
			b, err := hex.DecodeString(s)
			if err != nil {
				return c.Errorf("invalid hex")
			}
			c.Writer().Write(b)
			return 0
		}
		var out []byte
		for _, l := range splitLines(string(data)) {
			if i := strings.Index(l, ":"); i >= 0 {
				l = l[i+1:]
			}
			if i := strings.Index(l, "  "); i >= 0 {
				l = l[:i+0]
			}
			b, _ := hex.DecodeString(strings.Join(strings.Fields(l), ""))
			out = append(out, b...)
		}
		c.Writer().Write(out)
		return 0
	}
	if o.HasVal("l") {
		var n int
		fmt.Sscan(o.Val("l", "0"), &n)
		if n < len(data) {
			data = data[:n]
		}
	}
	if o.Has("p") {
		s := hex.EncodeToString(data)
		for len(s) > 60 {
			c.Emit(s[:60])
			s = s[60:]
		}
		if s != "" {
			c.Emit(s)
		}
		return 0
	}
	for off := 0; off < len(data); off += 16 {
		end := min(off+16, len(data))
		chunk := data[off:end]
		var hexs strings.Builder
		for i := 0; i < 16; i++ {
			if i < len(chunk) {
				fmt.Fprintf(&hexs, "%02x", chunk[i])
			} else {
				hexs.WriteString("  ")
			}
			if i%2 == 1 {
				hexs.WriteByte(' ')
			}
		}
		var asc strings.Builder
		for _, b := range chunk {
			if b >= 32 && b < 127 {
				asc.WriteByte(b)
			} else {
				asc.WriteByte('.')
			}
		}
		c.Emitf("%08x: %s %s", off, hexs.String(), asc.String())
	}
	return 0
}

// ---- gzip

func biGzip(c *Ctx, a []any, decompress bool) int {
	o, ok := c.opts(a, "-d,--decompress -k,--keep -c,--stdout -f,--force -1 -2 -3 -4 -5 -6 -7 -8 -9 -v -q -r -t,--test", false)
	if !ok {
		return 2
	}
	decompress = decompress || o.Has("d")
	if len(o.Args) == 0 {
		if decompress {
			zr, err := gzip.NewReader(c.stdin())
			if err != nil {
				return c.Errorf("not in gzip format")
			}
			io.Copy(c.Writer(), zr)
			return 0
		}
		zw := gzip.NewWriter(c.Writer())
		io.Copy(zw, strings.NewReader(strings.Join(c.Lines(), "\n")+"\n"))
		zw.Close()
		return 0
	}
	st := 0
	for _, f := range o.Args {
		in, err := os.Open(f)
		if err != nil {
			fmt.Fprintf(c.Err, "%s: %s: %s\n", c.Name, f, errText(err))
			st = 1
			continue
		}
		if decompress {
			zr, err := gzip.NewReader(in)
			if err != nil {
				in.Close()
				fmt.Fprintf(c.Err, "%s: %s: not in gzip format\n", c.Name, f)
				st = 1
				continue
			}
			if o.Has("c") {
				io.Copy(c.Writer(), zr)
				in.Close()
				continue
			}
			out := strings.TrimSuffix(strings.TrimSuffix(f, ".gz"), ".tgz")
			if out == f {
				out += ".out"
			}
			if strings.HasSuffix(f, ".tgz") {
				out += ".tar"
			}
			of, err := os.Create(out)
			if err == nil {
				io.Copy(of, zr)
				of.Close()
			}
			in.Close()
			if !o.Has("k") {
				os.Remove(f)
			}
			continue
		}
		if o.Has("c") {
			zw := gzip.NewWriter(c.Writer())
			io.Copy(zw, in)
			zw.Close()
			in.Close()
			continue
		}
		of, err := os.Create(f + ".gz")
		if err != nil {
			in.Close()
			st = 1
			continue
		}
		zw := gzip.NewWriter(of)
		zw.Name = filepath.Base(f)
		io.Copy(zw, in)
		zw.Close()
		of.Close()
		in.Close()
		if !o.Has("k") {
			os.Remove(f)
		}
	}
	return st
}

// ---- tar

func biTar(c *Ctx, a []any) int {
	// support old-style bundled flags (tar czf x.tgz dir)
	args := make([]any, 0, len(a))
	for i, x := range a {
		s := ToStr(x)
		if i == 0 && len(s) > 0 && s[0] != '-' && !strings.ContainsAny(s, "/.") {
			args = append(args, "-"+s)
			continue
		}
		args = append(args, x)
	}
	o, ok := c.opts(args, "-c,--create -x,--extract,--get -t,--list -z,--gzip,--gunzip -j,--bzip2 -v,--verbose -f,--file= -C,--directory= -a,--auto-compress -p,--preserve-permissions --strip-components= -k --exclude= -O,--to-stdout -h,--dereference -J -r -u", false)
	if !ok {
		return 2
	}
	archive := o.Val("f", "")
	dir := o.Val("C", "")
	gz := o.Has("z")
	if (strings.HasSuffix(archive, ".gz") || strings.HasSuffix(archive, ".tgz")) && !o.Has("c") {
		gz = true
	}
	if o.Has("a") && (strings.HasSuffix(archive, ".gz") || strings.HasSuffix(archive, ".tgz")) {
		gz = true
	}
	bz := o.Has("j") || strings.HasSuffix(archive, ".bz2")
	switch {
	case o.Has("c"):
		var w io.Writer = c.Writer()
		if archive != "" && archive != "-" {
			f, err := os.Create(archive)
			if err != nil {
				return c.Errorf("%s: %s", archive, errText(err))
			}
			defer f.Close()
			w = f
		}
		if gz {
			zw := gzip.NewWriter(w)
			defer zw.Close()
			w = zw
		}
		tw := tar.NewWriter(w)
		defer tw.Close()
		st := 0
		for _, root := range o.Args {
			base := root
			if dir != "" {
				base = filepath.Join(dir, root)
			}
			err := filepath.Walk(base, func(path string, fi os.FileInfo, err error) error {
				if err != nil {
					return err
				}
				for _, ex := range o.V["exclude"] {
					if wildcardMatch(ex, filepath.Base(path), true) {
						if fi.IsDir() {
							return filepath.SkipDir
						}
						return nil
					}
				}
				name := path
				if dir != "" {
					name, _ = filepath.Rel(dir, path)
				}
				name = filepath.ToSlash(name)
				link := ""
				if fi.Mode()&os.ModeSymlink != 0 {
					link, _ = os.Readlink(path)
				}
				hdr, err := tar.FileInfoHeader(fi, link)
				if err != nil {
					return err
				}
				hdr.Name = name
				if fi.IsDir() {
					hdr.Name += "/"
				}
				if err := tw.WriteHeader(hdr); err != nil {
					return err
				}
				if o.Has("v") {
					c.Err.Write([]byte(hdr.Name + "\n"))
				}
				if fi.Mode().IsRegular() {
					f, err := os.Open(path)
					if err != nil {
						return err
					}
					defer f.Close()
					_, err = io.Copy(tw, f)
					return err
				}
				return nil
			})
			if err != nil {
				fmt.Fprintf(c.Err, "tar: %s: %s\n", root, errText(err))
				st = 2
			}
		}
		return st
	case o.Has("x") || o.Has("t"):
		var r io.Reader = c.stdin()
		if archive != "" && archive != "-" {
			f, err := os.Open(archive)
			if err != nil {
				return c.Errorf("%s: %s", archive, errText(err))
			}
			defer f.Close()
			r = f
		}
		br := bufio.NewReader(r)
		if gz {
			zr, err := gzip.NewReader(br)
			if err != nil {
				return c.Errorf("This does not look like a tar archive")
			}
			r = zr
		} else if bz {
			r = bzip2.NewReader(br)
		} else {
			if magic, _ := br.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
				zr, err := gzip.NewReader(br)
				if err == nil {
					r = zr
				}
			} else {
				r = br
			}
		}
		tr := tar.NewReader(r)
		strip := 0
		fmt.Sscan(o.Val("strip-components", "0"), &strip)
		want := map[string]bool{}
		for _, n := range o.Args {
			want[strings.TrimSuffix(filepath.ToSlash(n), "/")] = true
		}
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return c.Errorf("%v", err)
			}
			name := hdr.Name
			if len(want) > 0 {
				ok := false
				for w := range want {
					if name == w || strings.HasPrefix(name, w+"/") || name == w+"/" {
						ok = true
					}
				}
				if !ok {
					continue
				}
			}
			if o.Has("t") {
				if o.Has("v") {
					c.Emitf("%s %d %s %s", hdr.FileInfo().Mode(), hdr.Size, hdr.ModTime.Format("2006-01-02 15:04"), name)
				} else {
					c.Emit(name)
				}
				continue
			}
			if strip > 0 {
				parts := strings.Split(strings.Trim(name, "/"), "/")
				if len(parts) <= strip {
					continue
				}
				name = strings.Join(parts[strip:], "/")
			}
			if o.Has("O") {
				io.Copy(c.Writer(), tr)
				continue
			}
			target := filepath.Join(dir, filepath.FromSlash(name))
			if !strings.HasPrefix(filepath.Clean(target)+string(filepath.Separator), filepath.Clean(dir)+string(filepath.Separator)) && dir != "" {
				return c.Errorf("refusing to extract '%s' outside target directory", name)
			}
			if strings.Contains(name, "..") && strings.HasPrefix(filepath.Clean(filepath.FromSlash(name)), "..") {
				return c.Errorf("refusing to extract '%s': path escapes target directory", name)
			}
			if o.Has("v") {
				c.Err.Write([]byte(name + "\n"))
			}
			switch hdr.Typeflag {
			case tar.TypeDir:
				os.MkdirAll(target, 0o755)
			case tar.TypeSymlink:
				os.MkdirAll(filepath.Dir(target), 0o755)
				os.Remove(target)
				os.Symlink(hdr.Linkname, target)
			case tar.TypeReg, tar.TypeRegA:
				if o.Has("k") {
					if _, err := os.Stat(target); err == nil {
						continue
					}
				}
				os.MkdirAll(filepath.Dir(target), 0o755)
				f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode).Perm()|0o200)
				if err != nil {
					fmt.Fprintf(c.Err, "tar: %s: %s\n", name, errText(err))
					continue
				}
				io.Copy(f, tr)
				f.Close()
				os.Chtimes(target, hdr.ModTime, hdr.ModTime)
			}
		}
		return 0
	}
	return c.Errorf("You must specify one of the '-c', '-x', or '-t' options")
}

// ---- zip

func biZip(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-r,--recurse-paths -q -v -9 -0 -j,--junk-paths -x= -m", false)
	if !ok {
		return 2
	}
	if len(o.Args) < 2 {
		return c.Errorf("usage: zip [-r] archive.zip file...")
	}
	name := o.Args[0]
	if !strings.HasSuffix(name, ".zip") {
		name += ".zip"
	}
	f, err := os.Create(name)
	if err != nil {
		return c.Errorf("%s: %s", name, errText(err))
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	defer zw.Close()
	add := func(path string, fi os.FileInfo) error {
		hdr, err := zip.FileInfoHeader(fi)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(path)
		if o.Has("j") {
			hdr.Name = filepath.Base(path)
		}
		if fi.IsDir() {
			hdr.Name += "/"
		} else {
			hdr.Method = zip.Deflate
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		if !o.Has("q") {
			c.Emitf("  adding: %s", hdr.Name)
		}
		if fi.Mode().IsRegular() {
			src, err := os.Open(path)
			if err != nil {
				return err
			}
			defer src.Close()
			_, err = io.Copy(w, src)
			return err
		}
		return nil
	}
	st := 0
	for _, p := range o.Args[1:] {
		fi, err := os.Stat(p)
		if err != nil {
			fmt.Fprintf(c.Err, "zip warning: name not matched: %s\n", p)
			st = 12
			continue
		}
		if fi.IsDir() && o.Has("r") {
			filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if info, e := d.Info(); e == nil {
					add(path, info)
				}
				return nil
			})
		} else if err := add(p, fi); err != nil {
			st = 1
		}
	}
	return st
}

func biUnzip(c *Ctx, a []any) int {
	o, ok := c.opts(a, "-l -o -n -q -d= -p -j -v", false)
	if !ok {
		return 2
	}
	if len(o.Args) == 0 {
		return c.Errorf("usage: unzip [-l] [-d dir] archive.zip")
	}
	zr, err := zip.OpenReader(o.Args[0])
	if err != nil {
		return c.Errorf("cannot open %s: %v", o.Args[0], err)
	}
	defer zr.Close()
	dest := o.Val("d", ".")
	if o.Has("l") {
		c.Emit("  Length      Date    Time    Name")
		var total int64
		for _, f := range zr.File {
			c.Emitf("%8d  %s  %s", f.UncompressedSize64, f.Modified.Format("2006-01-02 15:04"), f.Name)
			total += int64(f.UncompressedSize64)
		}
		c.Emitf("%8d                     %d files", total, len(zr.File))
		return 0
	}
	want := o.Args[1:]
	for _, f := range zr.File {
		if len(want) > 0 {
			ok := false
			for _, w := range want {
				if wildcardMatch(w, f.Name, true) {
					ok = true
				}
			}
			if !ok {
				continue
			}
		}
		target := filepath.Join(dest, filepath.FromSlash(f.Name))
		if rel, err := filepath.Rel(dest, target); err != nil || strings.HasPrefix(rel, "..") {
			fmt.Fprintf(c.Err, "unzip: skipping unsafe path %s\n", f.Name)
			continue
		}
		if f.FileInfo().IsDir() {
			os.MkdirAll(target, 0o755)
			continue
		}
		if o.Has("n") {
			if _, err := os.Stat(target); err == nil {
				continue
			}
		}
		os.MkdirAll(filepath.Dir(target), 0o755)
		rc, err := f.Open()
		if err != nil {
			continue
		}
		if o.Has("p") {
			io.Copy(c.Writer(), rc)
			rc.Close()
			continue
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode().Perm()|0o200)
		if err == nil {
			io.Copy(out, rc)
			out.Close()
			os.Chtimes(target, f.Modified, f.Modified)
			if !o.Has("q") {
				c.Emitf("  inflating: %s", target)
			}
		}
		rc.Close()
	}
	return 0
}
