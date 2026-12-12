//go:build linux

package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func memoryInfo() (total, free uint64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			total = v * 1024
		case "MemAvailable:":
			free = v * 1024
		}
	}
	return
}

var linuxFSMagic = map[int64]string{
	0x2011BAB0: "exFAT", 0x4d44: "FAT32", 0x5346544e: "NTFS", 0x65735546: "fuseblk",
	0xEF53: "ext4", 0x9123683E: "btrfs", 0x58465342: "xfs", 0x01021994: "tmpfs", 0x794c7630: "overlay",
}

func driveInfo(path string) DriveInfo {
	d := DriveInfo{Path: path}
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) == nil {
		d.Total = st.Blocks * uint64(st.Bsize)
		d.Free = st.Bavail * uint64(st.Bsize)
		d.FS = linuxFSMagic[int64(st.Type)]
		if d.FS == "" {
			d.FS = "unknown"
		}
	}
	// Prefer the type reported in /proc/mounts (resolves fuseblk -> ntfs/exfat).
	if raw, err := os.ReadFile("/proc/mounts"); err == nil {
		best := ""
		for _, line := range strings.Split(string(raw), "\n") {
			f := strings.Fields(line)
			if len(f) < 3 {
				continue
			}
			mp := strings.ReplaceAll(f[1], `\040`, " ")
			if (path == mp || strings.HasPrefix(path, strings.TrimSuffix(mp, "/")+"/")) && len(mp) >= len(best) {
				best = mp
				t := f[2]
				switch t {
				case "vfat":
					t = "FAT32"
				case "exfat":
					t = "exFAT"
				case "ntfs", "ntfs3":
					t = "NTFS"
				}
				if t != "fuseblk" {
					d.FS = t
				}
				dev := filepath.Base(f[0])
				d.Removable = isRemovable(dev)
			}
		}
	}
	return d
}

func isRemovable(dev string) bool {
	// /dev/sdb1 -> /sys/block/sdb/removable
	base := strings.TrimRightFunc(dev, func(r rune) bool { return r >= '0' && r <= '9' })
	raw, err := os.ReadFile(filepath.Join("/sys/block", base, "removable"))
	return err == nil && strings.TrimSpace(string(raw)) == "1"
}
