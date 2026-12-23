//go:build darwin

package platform

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func portOwnerInfo(port int) (OwnerInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-Fcn").Output() //nolint:gosec // fixed binary, numeric arg
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 && len(bytes.TrimSpace(out)) == 0 {
			return OwnerInfo{}, nil
		}
		return OwnerInfo{}, err
	}
	return parseLsof(out), nil
}

// parseLsof parses `lsof -F` output: lines prefixed p<pid>, c<command>, n<name>.
func parseLsof(out []byte) OwnerInfo {
	var info OwnerInfo
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			if info.PID != 0 {
				return info // first process wins
			}
			info.PID, _ = strconv.Atoi(line[1:])
		case 'c':
			if info.Name == "" {
				info.Name = strings.TrimSpace(line[1:])
			}
		}
	}
	return info
}
