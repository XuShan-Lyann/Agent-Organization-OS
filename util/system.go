// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package util

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/process"
	"github.com/the-open-agent/openagent/embedsupport"
	"github.com/the-open-agent/openagent/internal/cli"
)

type SystemInfo struct {
	CpuUsage     []float64 `json:"cpuUsage"`
	MemoryUsed   uint64    `json:"memoryUsed"`
	MemoryTotal  uint64    `json:"memoryTotal"`
	DiskUsed     uint64    `json:"diskUsed"`
	DiskTotal    uint64    `json:"diskTotal"`
	NetworkSent  uint64    `json:"networkSent"`
	NetworkRecv  uint64    `json:"networkRecv"`
	NetworkTotal uint64    `json:"networkTotal"`
}

type VersionInfo struct {
	Version      string `json:"version"`
	CommitId     string `json:"commitId"`
	CommitOffset int    `json:"commitOffset"`
}

// getCpuUsage get cpu usage
func getCpuUsage() ([]float64, error) {
	usage, err := cpu.Percent(time.Second, true)
	return usage, err
}

// getMemoryUsage get memory usage
func getMemoryUsage() (uint64, uint64, error) {
	virtualMem, err := mem.VirtualMemory()
	if err != nil {
		return 0, 0, err
	}

	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	proc, err := process.NewProcess(int32(os.Getpid()))
	if err != nil {
		return 0, 0, err
	}

	memInfo, err := proc.MemoryInfo()
	if err != nil {
		return 0, 0, err
	}

	return memInfo.RSS, virtualMem.Total, nil
}

func getRootPath() string {
	if dir, isExeDir := embedsupport.AppDir(); !isExeDir {
		return dir
	}
	_, filename, _, _ := runtime.Caller(0)
	return path.Dir(path.Dir(filename))
}

// getDiskUsage gets disk usage for OpenAgent's data directory
func getDiskUsage() (uint64, uint64, error) {
	dataPath := filepath.Join(getRootPath(), "data")

	// Calculate directory size recursively
	var size uint64
	err := filepath.Walk(dataPath, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			// If data directory doesn't exist, return 0 size
			return nil
		}
		if !info.IsDir() {
			size += uint64(info.Size())
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}

	// Get the disk total from the filesystem where data directory resides
	diskStat, err := disk.Usage(dataPath)
	if err != nil {
		// Fallback to root if data directory doesn't exist
		diskStat, err = disk.Usage("/")
		if err != nil {
			return 0, 0, err
		}
	}

	return size, diskStat.Total, nil
}

// getNetworkUsage gets OpenAgent process's own I/O usage
func getNetworkUsage() (uint64, uint64, uint64, error) {
	proc, err := process.NewProcess(int32(os.Getpid()))
	if err != nil {
		return 0, 0, 0, err
	}

	ioCounters, err := proc.IOCounters()
	if err != nil {
		return 0, 0, 0, err
	}
	bytesSent := ioCounters.WriteBytes
	bytesRecv := ioCounters.ReadBytes
	bytesTotal := bytesSent + bytesRecv
	return bytesSent, bytesRecv, bytesTotal, nil
}

func GetSystemInfo() (*SystemInfo, error) {
	cpuUsage, err := getCpuUsage()
	if err != nil {
		return nil, err
	}

	memoryUsed, memoryTotal, err := getMemoryUsage()
	if err != nil {
		return nil, err
	}

	diskUsed, diskTotal, err := getDiskUsage()
	if err != nil {
		return nil, err
	}

	networkSent, networkRecv, networkTotal, err := getNetworkUsage()
	if err != nil {
		return nil, err
	}

	res := &SystemInfo{
		CpuUsage:     cpuUsage,
		MemoryUsed:   memoryUsed,
		MemoryTotal:  memoryTotal,
		DiskUsed:     diskUsed,
		DiskTotal:    diskTotal,
		NetworkSent:  networkSent,
		NetworkRecv:  networkRecv,
		NetworkTotal: networkTotal,
	}
	return res, nil
}

// GetVersionInfo get git current commit and repo release version
func GetVersionInfo() (*VersionInfo, error) {
	res := &VersionInfo{
		Version:      "",
		CommitId:     "",
		CommitOffset: -1,
	}

	root := getRootPath()
	r, err := git.PlainOpen(root)
	if err != nil {
		// go-git selects its object hash at build time. Keep its existing
		// SHA-1 path and only try native Git for unsupported extensions.
		if errors.Is(err, git.ErrUnsupportedExtensionRepositoryFormatVersion) || errors.Is(err, git.ErrUnknownExtension) {
			if info, ok := sha256VersionInfo(root); ok {
				return info, nil
			}
		}
		return res, err
	}
	ref, err := r.Head()
	if err != nil {
		return res, err
	}
	tags, err := r.Tags()
	if err != nil {
		return res, err
	}
	tagMap := make(map[plumbing.Hash]string)
	err = tags.ForEach(func(t *plumbing.Reference) error {
		// This technique should work for both lightweight and annotated tags.
		revHash, err := r.ResolveRevision(plumbing.Revision(t.Name()))
		if err != nil {
			return err
		}
		tagMap[*revHash] = t.Name().Short()
		return nil
	})
	if err != nil {
		return res, err
	}

	cIter, err := r.Log(&git.LogOptions{From: ref.Hash()})
	if err != nil {
		return res, err
	}

	commitOffset := 0
	version := ""
	// iterates over the commits
	err = cIter.ForEach(func(c *object.Commit) error {
		tag, ok := tagMap[c.Hash]
		if ok {
			if version == "" {
				version = tag
			}
		}
		if version == "" {
			commitOffset++
		}
		return nil
	})
	if err != nil {
		return res, err
	}

	res = &VersionInfo{
		Version:      normalizeVersionInfoVersion(version, ref.Hash().String()),
		CommitId:     ref.Hash().String(),
		CommitOffset: commitOffset,
	}
	return res, nil
}

// sha256VersionInfo reads only the application's local checkout. On failure
// keep the original open error and allow build/file metadata to take over.
func sha256VersionInfo(root string) (*VersionInfo, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var env []string
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if !strings.HasPrefix(strings.ToUpper(key), "GIT_") {
			env = append(env, item)
		}
	}
	env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")
	read := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = root
		cmd.Env = append(env, "GIT_DIR="+filepath.Join(root, ".git"))
		out, err := cmd.Output()
		return string(out), err
	}
	format, err := read("rev-parse", "--show-object-format=storage")
	if err != nil || strings.TrimSpace(format) != "sha256" {
		return nil, false
	}

	// Include HEAD even with no tags. Annotated tags also produce a peeled
	// entry ending in ^{} whose object ID is the target commit.
	refs, err := read("show-ref", "--head", "--tags", "--dereference")
	if err != nil {
		return nil, false
	}
	var head string
	tags := make(map[string]string)
	for line := range strings.Lines(refs) {
		id, ref, _ := strings.Cut(strings.TrimSpace(line), " ")
		if ref == "HEAD" {
			head = id
		} else if tag, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
			tags[id] = strings.TrimSuffix(tag, "^{}")
		}
	}
	if len(head) != 64 {
		return nil, false
	}
	history, err := read("rev-list", "--parents", head)
	if err != nil {
		return nil, false
	}
	parents := make(map[string][]string)
	for line := range strings.Lines(history) {
		if fields := strings.Fields(line); len(fields) > 0 {
			parents[fields[0]] = fields[1:]
		}
	}
	if _, ok := parents[head]; !ok {
		return nil, false
	}

	// Match go-git's default preorder traversal, including merges. Native
	// Git's date ordering and describe distance can pick a different tag.
	offset := 0
	version := ""
	stack := []string{head}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		next, unseen := parents[id]
		if !unseen {
			continue
		}
		delete(parents, id)
		if version = tags[id]; version != "" {
			break
		}
		offset++
		for i := len(next) - 1; i >= 0; i-- {
			stack = append(stack, next[i])
		}
	}
	return &VersionInfo{Version: normalizeVersionInfoVersion(version, head), CommitId: head, CommitOffset: offset}, true
}

func normalizeVersionInfoVersion(version string, commitId string) string {
	if version != "" {
		return version
	}
	return shortCommitId(commitId)
}

func shortCommitId(commitId string) string {
	if len(commitId) <= 8 {
		return commitId
	}
	return commitId[:8]
}

func GetVersionInfoFromBuild() (*VersionInfo, bool) {
	hasVersion := cli.Version != "" && cli.Version != "dev"
	hasCommit := cli.Commit != "" && cli.Commit != "unknown"
	if !hasVersion && !hasCommit {
		return &VersionInfo{
			Version:      "",
			CommitId:     "",
			CommitOffset: -1,
		}, false
	}

	version := cli.Version
	if !hasVersion {
		version = ""
	}
	commitId := cli.Commit
	if !hasCommit {
		commitId = ""
	}
	version = normalizeVersionInfoVersion(version, commitId)

	return &VersionInfo{
		Version:      version,
		CommitId:     commitId,
		CommitOffset: -1,
	}, true
}

func GetVersionInfoFromFile() (*VersionInfo, error) {
	res := &VersionInfo{
		Version:      "",
		CommitId:     "",
		CommitOffset: -1,
	}

	file, err := os.Open(filepath.Clean(path.Join(getRootPath(), "version_info.txt")))
	if err != nil {
		return res, err
	}
	defer file.Close()

	// Read file contents line by line
	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		// Use regular expressions to match strings
		re := regexp.MustCompile(`\{([^{}]+)\}`)
		versionInfo := scanner.Text()
		matches := re.FindStringSubmatch(versionInfo)
		if len(matches) > 1 {
			split := strings.Split(matches[1], " ")
			version := split[0]
			commitId := split[1]
			commitOffset, _ := strconv.Atoi(split[2])
			res = &VersionInfo{
				Version:      version,
				CommitId:     commitId,
				CommitOffset: commitOffset,
			}
			break
		}
	}

	if err := scanner.Err(); err != nil {
		return res, err
	}

	return res, nil
}
