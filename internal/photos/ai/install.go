package ai

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// download is a file with a fixed checksum. When members is set it is an
// archive, and only those files are kept.
type download struct {
	name, url, sha256 string
	size              int64
	members           map[string]string // name in the archive to our name
}

const (
	runtimeURL = "https://github.com/microsoft/onnxruntime/releases/download/v1.23.2/"
	hub        = "https://huggingface.co/"
	clipRepo   = hub + "Xenova/clip-vit-base-patch32/resolve/6b7c523703ae26e39be4b03774966f8571c7f523/"
	ocrRepo    = hub + "monkt/paddleocr-onnx/resolve/7b02d0a30a07ba2b92ad1ff5a8941ae2c633de65/"
)

var models = []download{
	{name: "faces.onnx", url: hub + "opencv/face_detection_yunet/resolve/3cc26e7f1014a5ee5d74a42acee58bafc9d0a310/face_detection_yunet_2023mar.onnx", sha256: "8f2383e4dd3cfbb4553ea8718107fc0423210dc964f9f4280604804ed2552fa4", size: 232589},
	{name: "who.onnx", url: hub + "opencv/face_recognition_sface/resolve/3d7082438a6e4551e840c9b2bb60b71e8da4b524/face_recognition_sface_2021dec.onnx", sha256: "0ba9fbfa01b5270c96627c4ef784da859931e02f04419c829e83484087c34e79", size: 38_700_000},
	{name: "words.onnx", url: clipRepo + "onnx/text_model_quantized.onnx", sha256: "73baab855d406190da9faa498cfedf65f15cf309f4cc7385b7b032e6d08e5c3a", size: 64_500_000},
	{name: "merges.txt", url: clipRepo + "merges.txt", sha256: "9fd691f7c8039210e0fced15865466c65820d09b63988b0174bfe25de299051a", size: 525_000},
	{name: "lines.onnx", url: hub + "SWHL/RapidOCR/resolve/1cfba2e90fc938db55889873735088de210cc173/PP-OCRv4/ch_PP-OCRv4_det_infer.onnx", sha256: "d2a7720d45a54257208b1e13e36a8479894cb74155a5efe29462512d42f49da9", size: 4_700_000},
	{name: "read.onnx", url: ocrRepo + "languages/latin/rec.onnx", sha256: "614ffc2d6d3902d360fad7f1b0dd455ee45e877069d14c4e51a99dc4ef144409", size: 7_900_000},
	{name: "letters.txt", url: ocrRepo + "languages/latin/dict.txt", sha256: "3c0a8a79b612653c25f765271714f71281e4e955962c153e272b7b8c1d2b13ff", size: 3_000},
}

func files(gpu bool) []download {
	out := slices.Clone(models)
	if gpu { // graphics cards work better with this one
		out = append(out, download{name: "scene-gpu.onnx", url: clipRepo + "onnx/vision_model_fp16.onnx", sha256: "35c4e0fb0aeee527dcde1693520b214a34424a786babd530f35366bad5844efd", size: 176_000_000})
	} else {
		out = append(out, download{name: "scene.onnx", url: clipRepo + "onnx/vision_model_quantized.onnx", sha256: "583fd1110a514667812fee7d684952aaf82a99b959760c8d7dca7e0ab9839299", size: 89_000_000})
	}
	add := func(name, sum string, size int64, members map[string]string) {
		out = append(out, download{name: name, url: runtimeURL + name, sha256: sum, size: size, members: members})
	}
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64":
		if gpu {
			add("onnxruntime-linux-x64-gpu-1.23.2.tgz", "2083e361072a79ce16a90dcd5f5cb3ab92574a82a3ce0ac01e5cfa3158176f53", 241_000_000,
				map[string]string{"libonnxruntime.so.1.23.2": library(true), "libonnxruntime_providers_cuda.so": "", "libonnxruntime_providers_shared.so": ""})
		} else {
			add("onnxruntime-linux-x64-1.23.2.tgz", "1fa4dcaef22f6f7d5cd81b28c2800414350c10116f5fdd46a2160082551c5f9b", 8_300_000, map[string]string{"libonnxruntime.so.1.23.2": library(false)})
		}
	case "linux/arm64":
		add("onnxruntime-linux-aarch64-1.23.2.tgz", "7c63c73560ed76b1fac6cff8204ffe34fe180e70d6582b5332ec094810241e5c", 7_300_000, map[string]string{"libonnxruntime.so.1.23.2": library(gpu)})
	case "darwin/arm64":
		add("onnxruntime-osx-arm64-1.23.2.tgz", "b4d513ab2b26f088c66891dbbc1408166708773d7cc4163de7bdca0e9bbb7856", 9_000_000, map[string]string{"libonnxruntime.1.23.2.dylib": library(gpu)})
	case "darwin/amd64":
		add("onnxruntime-osx-x86_64-1.23.2.tgz", "d10359e16347b57d9959f7e80a225a5b4a66ed7d7e007274a15cae86836485a6", 10_000_000, map[string]string{"libonnxruntime.1.23.2.dylib": library(gpu)})
	case "windows/amd64", "windows/arm64":
		arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
		if gpu {
			out = append(out, download{name: "directml-runtime.zip", url: "https://api.nuget.org/v3-flatcontainer/microsoft.ml.onnxruntime.directml/1.23.0/microsoft.ml.onnxruntime.directml.1.23.0.nupkg",
				sha256: "a33ec2382b3c440bab74042a135733bb6e5085f293b908d3997688a58fe307e7", size: 12_700_000, members: map[string]string{"runtimes/win-" + arch + "/native/onnxruntime.dll": library(true)}},
				download{name: "directml.zip", url: "https://api.nuget.org/v3-flatcontainer/microsoft.ai.directml/1.15.4/microsoft.ai.directml.1.15.4.nupkg",
					sha256: "4e7cb7ddce8cf837a7a75dc029209b520ca0101470fcdf275c1f49736a3615b9", size: 202_000_000, members: map[string]string{"bin/" + arch + "-win/DirectML.dll": "DirectML.dll"}})
		} else if arch == "x64" {
			add("onnxruntime-win-x64-1.23.2.zip", "0b38df9af21834e41e73d602d90db5cb06dbd1ca618948b8f1d66d607ac9f3cd", 78_000_000, map[string]string{"lib/onnxruntime.dll": library(false)})
		} else {
			add("onnxruntime-win-arm64-1.23.2.zip", "1cfe88b6435df3b5fb0e9f6bd7d6f5df1e887b6174de7f6e2a47bab956f3f168", 78_000_000, map[string]string{"lib/onnxruntime.dll": library(false)})
		}
	}
	return out
}

// library is our name for the file with the AI runtime.
func library(gpu bool) string {
	name := map[string]string{"windows": "onnxruntime.dll", "darwin": "libonnxruntime.dylib"}[runtime.GOOS]
	if name == "" {
		name = "libonnxruntime.so"
	}
	if gpu {
		return "gpu-" + name
	}
	return name
}

// Supported reports whether AI can run on this kind of computer.
func Supported() bool { return supported }

// Size is about how many bytes Install downloads.
func Size(gpu bool) int64 {
	var n int64
	for _, d := range files(gpu) {
		n += d.size
	}
	return n
}

func (d download) keeps() []string {
	if d.members == nil {
		return []string{d.name}
	}
	var out []string
	for from, to := range d.members {
		if to == "" {
			to = path.Base(from)
		}
		out = append(out, to)
	}
	return out
}

func (d download) here(dir string) bool {
	for _, f := range d.keeps() {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			return false
		}
	}
	return true
}

// Installed reports whether everything is there. Files get their name only
// after their checksum was right.
func Installed(dir string, gpu bool) bool {
	return !slices.ContainsFunc(files(gpu), func(d download) bool { return !d.here(dir) })
}

// Install downloads what is missing.
func Install(ctx context.Context, dir string, gpu bool, report func(done, total int64)) error {
	if !supported {
		return errors.New("AI does not run on this kind of computer. Run it on another one")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	total, done := Size(gpu), int64(0)
	for _, d := range files(gpu) {
		if !d.here(dir) {
			if err := d.fetch(ctx, dir, func(n int64) { report(min(done+n, total), total) }); err != nil {
				return fmt.Errorf("download %s: %w", d.name, err)
			}
		}
		done += d.size
		report(done, total)
	}
	return nil
}

var client = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: time.Minute, ForceAttemptHTTP2: true}}

type counter struct {
	n    int64
	last time.Time
	fn   func(int64)
}

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	if time.Since(c.last) > time.Second {
		c.last = time.Now()
		c.fn(c.n)
	}
	return len(p), nil
}

func (d download) fetch(ctx context.Context, dir string, report func(int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the server answered %s", res.Status)
	}
	tmp, err := os.CreateTemp(dir, "part-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // does nothing after a rename
	defer tmp.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h, &counter{fn: report}), io.LimitReader(res.Body, 1<<30)); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != d.sha256 {
		return errors.New("the file is not the one that was expected, so it was not used")
	}
	if d.members == nil {
		if err := tmp.Close(); err != nil {
			return err
		}
		return os.Rename(tmp.Name(), filepath.Join(dir, d.name))
	}
	if strings.HasSuffix(d.name, ".zip") {
		size, err := tmp.Seek(0, io.SeekEnd)
		if err != nil {
			return err
		}
		return d.unzip(tmp, size, dir)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return d.untar(tmp, dir)
}

// member returns our name for a file in an archive, or "" to leave it out.
func (d download) member(name string) string {
	for from, to := range d.members {
		if name == from || strings.HasSuffix(name, "/"+from) {
			if to == "" {
				to = path.Base(from)
			}
			return to
		}
	}
	return ""
}

func (d download) unzip(r io.ReaderAt, size int64, dir string) error {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return err
	}
	for _, f := range z.File {
		if to := d.member(f.Name); to != "" {
			in, err := f.Open()
			if err != nil {
				return err
			}
			err = keep(in, filepath.Join(dir, to))
			in.Close()
			if err != nil {
				return err
			}
		}
	}
	return d.complete(dir)
}

func (d download) untar(r io.Reader, dir string) error {
	z, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	t := tar.NewReader(z)
	for {
		h, err := t.Next()
		if err == io.EOF {
			return d.complete(dir)
		}
		if err != nil {
			return err
		}
		if to := d.member(h.Name); to != "" && h.Typeflag == tar.TypeReg {
			if err := keep(t, filepath.Join(dir, to)); err != nil {
				return err
			}
		}
	}
}

func (d download) complete(dir string) error {
	if !d.here(dir) {
		return errors.New("a file is missing from the download")
	}
	return nil
}

func keep(r io.Reader, final string) error {
	f, err := os.OpenFile(final+".part", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o750)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err := errors.Join(err, f.Close()); err != nil {
		os.Remove(final + ".part")
		return err
	}
	return os.Rename(final+".part", final)
}
