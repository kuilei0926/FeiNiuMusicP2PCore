// Command build produces every platform artifact from the same protocol source.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const mobileVersion = "v0.0.0-20261210021432-8278c22f72ca"

func main() {
	target := flag.String("target", "desktop", "desktop, android, ios")
	output := flag.String("out", "", "output file/directory")
	app := flag.String("app", "", "optional FeiNiuMusic root to install the built artifact")
	goos := flag.String("os", runtime.GOOS, "desktop OS: windows, linux, darwin")
	goarch := flag.String("arch", runtime.GOARCH, "desktop architecture: amd64, arm64, arm")
	sdk := flag.String("sdk", "", "Android SDK directory")
	ndk := flag.String("ndk", "", "Android NDK directory")
	androidABIs := flag.String("android-abis", "arm64", "comma-separated Android ABIs: arm64, arm, amd64")
	flag.Parse()
	root, err := os.Getwd()
	check(err)
	if _, err := os.Stat(filepath.Join(root, "tunnel.go")); err != nil {
		check(fmt.Errorf("run from the FeiNiuMusicP2PCore root: %w", err))
	}
	if *target != "desktop" && *target != "android" && *target != "ios" {
		check(fmt.Errorf("unknown target %q", *target))
	}
	if *target == "desktop" {
		validOS := *goos == "windows" || *goos == "linux" || *goos == "darwin"
		validArch := *goarch == "amd64" || *goarch == "arm64" || (*goos == "linux" && *goarch == "arm")
		if !validOS || !validArch {
			check(fmt.Errorf("unsupported desktop platform %s/%s", *goos, *goarch))
		}
	}
	var normalizedABIs []string
	if *target == "android" {
		seenABIs := map[string]bool{}
		for _, raw := range strings.Split(*androidABIs, ",") {
			abi := strings.TrimSpace(raw)
			if abi != "arm64" && abi != "arm" && abi != "amd64" {
				check(fmt.Errorf("unsupported Android ABI %q", abi))
			}
			if !seenABIs[abi] {
				seenABIs[abi] = true
				normalizedABIs = append(normalizedABIs, abi)
			}
		}
		if len(normalizedABIs) == 0 {
			check(fmt.Errorf("at least one Android ABI is required"))
		}
		*androidABIs = strings.Join(normalizedABIs, ",")
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	helperName := "fn-p2p"
	if *goos == "windows" {
		helperName += ".exe"
	}
	out := *output
	if out == "" {
		switch *target {
		case "desktop":
			out = filepath.Join(root, "dist", *goos+"_"+*goarch, helperName)
		case "android":
			out = filepath.Join(root, "dist", "android-"+strings.Join(normalizedABIs, "-"), "fnp2p.aar")
		case "ios":
			out = filepath.Join(root, "dist/ios/Fnp2p.xcframework")
		}
	}
	out, err = filepath.Abs(out)
	check(err)
	defer func() {
		destination := out
		if *app != "" {
			appRoot, err := filepath.Abs(*app)
			check(err)
			if _, err := os.Stat(filepath.Join(appRoot, "pubspec.yaml")); err != nil {
				check(fmt.Errorf("invalid app root: %w", err))
			}
			switch *target {
			case "android":
				destination = filepath.Join(appRoot, "native/p2p/android/fnp2p.aar")
			case "ios":
				destination = filepath.Join(appRoot, "native/p2p/apple/Fnp2p.xcframework")
			default:
				destination = filepath.Join(appRoot, "native/p2p/bin", *goos+"_"+*goarch, helperName)
			}
			check(copyArtifact(out, destination))
			fmt.Println("Installed P2P artifact:", destination)
		}
		check(writeManifest(root, destination, *target, *goos, *goarch, *androidABIs))
	}()
	if fresh(root, out) {
		fmt.Println("P2P artifact is current:", out)
		return
	}
	check(os.MkdirAll(filepath.Dir(out), 0755))
	if *target == "desktop" {
		check(os.Setenv("GOOS", *goos))
		check(os.Setenv("GOARCH", *goarch))
		check(os.Setenv("CGO_ENABLED", "0"))
		run("go", "build", "-trimpath", "-ldflags=-s -w", "-o", out, "./cmd/helper")
		return
	}
	if *target == "ios" && runtime.GOOS != "darwin" {
		check(fmt.Errorf("iOS builds require macOS and Xcode"))
	}
	if *sdk != "" {
		check(os.Setenv("ANDROID_HOME", *sdk))
	}
	if *ndk != "" {
		check(os.Setenv("ANDROID_NDK_HOME", *ndk))
	}
	tools := filepath.Join(root, ".tools/bin")
	check(os.MkdirAll(tools, 0755))
	check(os.Setenv("GOBIN", tools))
	check(os.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH")))
	for _, name := range []string{"gomobile", "gobind"} {
		binary := filepath.Join(tools, name+suffix)
		if _, err := os.Stat(binary); err != nil {
			run("go", "install", "golang.org/x/mobile/cmd/"+name+"@"+mobileVersion)
		}
	}
	args := []string{"bind", "-trimpath", "-ldflags=-s -w", "-o", out}
	if *target == "android" {
		targets := make([]string, 0, len(normalizedABIs))
		for _, abi := range normalizedABIs {
			targets = append(targets, "android/"+abi)
		}
		args = append(args, "-target="+strings.Join(targets, ","), "-androidapi=27", "-javapkg=com.feiniu.music.core")
	} else {
		args = append(args, "-target=ios,iossimulator", "-iosversion=15.0", "-prefix=FnP2p")
	}
	args = append(args, "./mobile")
	run(filepath.Join(tools, "gomobile"+suffix), args...)
}

func copyArtifact(source, destination string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return filepath.WalkDir(source, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			relative, err := filepath.Rel(source, path)
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return os.MkdirAll(filepath.Join(destination, relative), 0755)
			}
			return copyArtifact(path, filepath.Join(destination, relative))
		})
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0755); err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func writeManifest(root, artifact, target, goos, goarch, androidABIs string) error {
	files := map[string]string{}
	err := filepath.WalkDir(artifact, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		name, err := filepath.Rel(filepath.Dir(artifact), path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(name)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		return err
	}
	sourceHash := sha256.New()
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == ".tools" || entry.Name() == ".git" || entry.Name() == "dist") {
			return filepath.SkipDir
		}
		if !entry.IsDir() && (strings.HasSuffix(path, ".go") || entry.Name() == "go.mod" || entry.Name() == "go.sum") {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			name, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			fmt.Fprintln(sourceHash, filepath.ToSlash(name))
			sourceHash.Write(data)
		}
		return nil
	})
	if err != nil {
		return err
	}
	version := os.Getenv("FNP2P_VERSION")
	if version == "" {
		version = "dev"
	}
	data := map[string]any{
		"core": "FeiNiuMusicP2PCore", "version": version,
		"git_commit": os.Getenv("GITHUB_SHA"),
		"target": target, "go_version": runtime.Version(),
		"source_sha256": hex.EncodeToString(sourceHash.Sum(nil)), "files_sha256": files,
	}
	if target == "desktop" {
		data["platform"] = goos + "/" + goarch
	}
	if target == "android" {
		data["android_abis"] = strings.Split(androidABIs, ",")
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	name := target
	if target == "desktop" {
		name += "_" + goos + "_" + goarch
	}
	if target == "android" {
		name += "_" + strings.ReplaceAll(androidABIs, ",", "-")
	}
	manifestPath := filepath.Join(root, "dist", "manifests", name+".json")
	if err := os.MkdirAll(filepath.Dir(manifestPath), 0755); err != nil {
		return err
	}
	return os.WriteFile(manifestPath, append(encoded, 10), 0644)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(name string, args ...string) {
	c := exec.Command(name, args...)
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	c.Env = os.Environ()
	check(c.Run())
}
func fresh(root, output string) bool {
	info, err := os.Stat(output)
	if err != nil {
		return false
	}
	modified := info.ModTime()
	if info.IsDir() {
		marker, err := os.Stat(filepath.Join(output, "Info.plist"))
		if err != nil {
			return false
		}
		modified = marker.ModTime()
	}
	latest := time.Time{}
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == ".tools" || entry.Name() == "dist" || entry.Name() == ".git" || strings.HasSuffix(entry.Name(), ".xcframework")) {
			return filepath.SkipDir
		}
		if !entry.IsDir() && (strings.HasSuffix(path, ".go") || entry.Name() == "go.mod" || entry.Name() == "go.sum") {
			i, err := entry.Info()
			if err != nil {
				return err
			}
			if i.ModTime().After(latest) {
				latest = i.ModTime()
			}
		}
		return nil
	})
	return err == nil && !latest.After(modified)
}
