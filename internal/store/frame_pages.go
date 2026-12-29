package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math"

	"conduit/internal/engine"
)

const (
	framesPerPage = 1024
	frameBytes    = 20 // uint32 ordinal, binary64 presentation time and SSIM
	maxPages      = 2048
)

var errFrameEvidence = errors.New("incomplete or oversized frame evidence")

// FramePages is private to one validation. Nothing is written to disk until
// the attempt passes its terminal lease and session checks.
type FramePages struct {
	pages    [][]byte
	manifest []byte
	count    int
	last     engine.Frame
	worst    engine.Frame
	overflow bool
}

func (p *FramePages) Add(f engine.Frame) error {
	// Continue the independent checks even if this output can only be
	// staged. Never publish a truncated sequence or a digest for one.
	if p.count >= maxPages*framesPerPage {
		p.overflow = true
		p.pages = nil
		p.manifest = nil
		return nil
	}
	if f.Ordinal < 0 || uint64(f.Ordinal) > math.MaxUint32 ||
		!(f.Time >= 0 && f.Time < math.Inf(1) && f.Score >= -1 && f.Score < .8) ||
		p.count > 0 && (f.Ordinal <= p.last.Ordinal || f.Time < p.last.Time) {
		return errFrameEvidence
	}
	if p.count == 0 || f.Score < p.worst.Score {
		p.worst = f
	}
	if p.count%framesPerPage == 0 {
		p.pages = append(p.pages, make([]byte, 0, framesPerPage*frameBytes))
	}
	i := len(p.pages) - 1
	b := binary.LittleEndian.AppendUint32(p.pages[i], uint32(f.Ordinal))
	b = binary.LittleEndian.AppendUint64(b, math.Float64bits(f.Time))
	p.pages[i] = binary.LittleEndian.AppendUint64(b, math.Float64bits(f.Score))
	p.manifest = nil
	p.last = f
	p.count++
	return nil
}

func (p *FramePages) hashes() []byte {
	if p.manifest == nil {
		p.manifest = make([]byte, 0, len(p.pages)*sha256.Size)
		for _, page := range p.pages {
			h := sha256.Sum256(page)
			p.manifest = append(p.manifest, h[:]...)
		}
	}
	return p.manifest
}

func frameDigest(hashes []byte) string {
	h := sha256.Sum256(hashes)
	return hex.EncodeToString(h[:])
}

func (p *FramePages) Digest() string {
	if p.overflow {
		return ""
	}
	return frameDigest(p.hashes())
}

type FramePage struct {
	Total int            `json:"total"`
	Items []engine.Frame `json:"items"`
}

// The ordered hash manifest is itself bound to the report. A seek checks just
// its pages; opening a comparison and committing a decision check every page.
func (e ReviewEvidence) readPages(r reader, id int64, first, end int, dst *FramePage) error {
	query := `SELECT page,frames FROM review_pages WHERE artifact_id=? AND page>=? AND page<? ORDER BY page`
	lo, hi := first/framesPerPage, (end+framesPerPage-1)/framesPerPage
	if dst == nil {
		hi = maxPages
	}
	rows, err := r.Query(query, id, lo, hi)
	if err != nil {
		return err
	}
	defer rows.Close()
	pages := len(e.hashes) / sha256.Size
	for rows.Next() {
		var index int
		var data sql.RawBytes
		if err := rows.Scan(&index, &data); err != nil {
			return err
		}
		base := index * framesPerPage
		if index != lo || index >= pages || len(data) != min(framesPerPage, e.Quality.Count-base)*frameBytes ||
			sha256.Sum256(data) != [sha256.Size]byte(e.hashes[index*sha256.Size:]) {
			return ErrConflict
		}
		if dst != nil {
			for i := max(first-base, 0); i < min(end-base, framesPerPage); i++ {
				b := data[i*frameBytes:]
				dst.Items = append(dst.Items, engine.Frame{
					Ordinal: int(binary.LittleEndian.Uint32(b)),
					Time:    math.Float64frombits(binary.LittleEndian.Uint64(b[4:])),
					Score:   math.Float64frombits(binary.LittleEndian.Uint64(b[12:])),
				})
			}
		}
		lo++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if lo != min(hi, pages) {
		return ErrConflict
	}
	return nil
}

func (s *Store) ReviewFrames(id int64, digest string, offset, limit int) (FramePage, error) {
	if offset < 0 || limit < 1 || limit > framesPerPage {
		return FramePage{}, ErrInvalid
	}
	e, err := loadReviewEvidence(s.db, id)
	if err != nil || digest != e.Digest {
		return FramePage{}, ErrConflict
	}
	p := FramePage{Total: e.Quality.Count, Items: []engine.Frame{}}
	if offset < p.Total {
		end := min(p.Total, offset+limit)
		p.Items = make([]engine.Frame, 0, end-offset)
		if err := e.readPages(s.db, id, offset, end, &p); err != nil {
			return FramePage{}, err
		}
	}
	return p, nil
}
