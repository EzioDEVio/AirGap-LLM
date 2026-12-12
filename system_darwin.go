//go:build darwin

package main

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func memoryInfo() (total, free uint64) {
	if out, err := exec.Command("sysctl", "-n", "hw.memsize").Output(); err == nil {
		total, _ = strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	}
	// vm_stat: free + inactive + speculative pages are reclaimable.
	if out, err := exec.Command("vm_stat").Output(); err == nil {
		page := uint64(4096)
		lines := strings.Split(string(out), "\n")
		if len(lines) > 0 {
			if i := strings.Index(lines[0], "page size of "); i >= 0 {
				f := strings.Fields(lines[0][i+13:])
				if len(f) > 0 {
					if p, err := strconv.ParseUint(f[0], 10, 64); err == nil {
						page = p
					}
				}
			}
		}
		var pages uint64
		for _, l := range lines {
			for _, k := range []string{"Pages free:", "Pages inactive:", "Pages speculative:"} {
				if strings.HasPrefix(l, k) {
					v, _ := strconv.ParseUint(strings.Trim(strings.TrimSpace(l[len(k):]), "."), 10, 64)
					pages += v
				}
			}
		}
		free = pages * page
	}
	return
}

func driveInfo(path string) DriveInfo {
	d := DriveInfo{Path: path}
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) == nil {
		d.Total = st.Blocks * uint64(st.Bsize)
		d.Free = st.Bavail * uint64(st.Bsize)
		b := make([]byte, 0, 16)
		for _, c := range st.Fstypename {
			if c == 0 {
				break
			}
			b = append(b, byte(c))
		}
		switch t := string(b); t {
		case "exfat":
			d.FS = "exFAT"
		case "msdos":
			d.FS = "FAT32"
		case "ntfs":
			d.FS = "NTFS"
		case "apfs":
			d.FS = "APFS"
		case "hfs":
			d.FS = "HFS"
		default:
			d.FS = t
		}
		d.Removable = strings.HasPrefix(path, "/Volumes/")
	}
	return d
}
