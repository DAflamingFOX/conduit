package processors

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Count the actual media payload. Container size and advertised bit rates are
// particularly misleading when adding stereo tracks or removing subtitles.
type payload struct {
	size, count, hashes int64
	first, last         float64
	timed               bool
	digest              hash.Hash
}

func (p *payload) span() float64 { return p.last - p.first }

// Read only the primary video for a trial. The server also verifies each
// copied stream by accumulating fixed-length packet hashes in demux order.
// No packet or filename supplied by a worker is trusted as a measurement.
func measure(ctx context.Context, f *os.File, verify bool) (map[int]*payload, error) {
	args := []string{"-v", "error", "-of", "default=nw=1", "-show_entries", "packet=stream_index,size,pts_time,data_hash:packet_side_data="}
	if verify {
		args = append(args, "-show_data_hash", "sha256")
	} else {
		args = append(args, "-select_streams", "V:0")
	}
	cmd := exec.CommandContext(ctx, "ffprobe", append(args, inputArgs()...)...)
	stderr := boundedLog{limit: 4096}
	cmd.ExtraFiles, cmd.Stderr = []*os.File{f}, &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stats, err := readPackets(pipe, verify)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return nil, toolError(ctx, "measuring streams", err, &stderr)
	}
	if err := toolError(ctx, "ffprobe", cmd.Wait(), &stderr); err != nil {
		return nil, err
	}
	if stderr.buf.Len() != 0 {
		return nil, fmt.Errorf("reading packets: %s", strings.TrimSpace(stderr.buf.String()))
	}
	return stats, nil
}

func readPackets(r io.Reader, verify bool) (map[int]*payload, error) {
	streams := make(map[int]*payload)
	var p *payload
	s := bufio.NewScanner(r)
	for s.Scan() {
		key, value, _ := bytes.Cut(s.Bytes(), []byte{'='})
		if string(key) == "stream_index" {
			id, err := strconv.Atoi(string(value))
			if err != nil || id < 0 {
				return nil, errors.New("invalid packet stream index")
			}
			p = streams[id]
			if p == nil {
				p = &payload{}
				if verify {
					p.digest = sha256.New()
				}
				streams[id] = p
			}
			continue
		}
		if p == nil {
			return nil, errors.New("missing packet stream index")
		}
		switch string(key) {
		case "size":
			n, err := strconv.ParseInt(string(value), 10, 64)
			if err != nil || n < 0 || n > math.MaxInt64-p.size {
				return nil, errors.New("invalid packet size")
			}
			p.size += n
			p.count++
		case "pts_time":
			if bytes.Equal(value, []byte("N/A")) {
				continue
			}
			pts, err := strconv.ParseFloat(string(value), 64)
			if err != nil || math.IsNaN(pts) || math.IsInf(pts, 0) {
				return nil, errors.New("invalid presentation time")
			}
			if !p.timed {
				p.first, p.last, p.timed = pts, pts, true
			} else {
				p.first, p.last = min(p.first, pts), max(p.last, pts)
			}
		case "data_hash":
			hex, ok := bytes.CutPrefix(value, []byte("SHA256:"))
			if !ok || !verify || len(hex) != 2*sha256.Size {
				return nil, errors.New("missing packet hash")
			}
			p.digest.Write(hex)
			p.hashes++
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	for _, p := range streams {
		if p.count == 0 || (verify && p.hashes != p.count) {
			return nil, errors.New("incomplete packet measurements")
		}
	}
	return streams, nil
}

func samePayload(a, b *payload) bool {
	if a == nil || b == nil {
		return a == b // e.g. a sparse subtitle track with no cues in this clip
	}
	return a.count == b.count && a.size == b.size && bytes.Equal(a.digest.Sum(nil), b.digest.Sum(nil))
}
