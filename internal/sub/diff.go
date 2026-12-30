package sub

import (
	"fmt"
	"strings"
)

const (
	maxLCSCells    = 2_500_000
	diffContext    = 3
	maxUnifiedLen  = 256 * 1024 // 256 KB display cap
)

type DiffResult struct {
	Changed      bool   `json:"changed"`
	AddedLines   int    `json:"added_lines"`
	RemovedLines int    `json:"removed_lines"`
	Truncated    bool   `json:"truncated"`
	Unified      string `json:"unified"`
	BaselineSize int    `json:"baseline_size"`
	LatestSize   int    `json:"latest_size"`
}

func normalizeLineEndings(data []byte) string {
	s := string(data)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// ComputeLineDiff produces a unified line diff between baseline and latest bytes.
// For very large files (len(a)*len(b) > maxLCSCells), it falls back to a prefix/suffix-trimmed
// comparison summary so memory and CPU stay bounded.
func ComputeLineDiff(baseline, latest []byte) DiffResult {
	res := DiffResult{
		BaselineSize: len(baseline),
		LatestSize:   len(latest),
	}
	normA := normalizeLineEndings(baseline)
	normB := normalizeLineEndings(latest)
	if normA == normB {
		return res
	}
	res.Changed = true

	aLines := splitLines(normA)
	bLines := splitLines(normB)

	// Trim common prefix and suffix to shrink DP matrix substantially
	prefix := 0
	for prefix < len(aLines) && prefix < len(bLines) && aLines[prefix] == bLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(aLines)-prefix && suffix < len(bLines)-prefix &&
		aLines[len(aLines)-1-suffix] == bLines[len(bLines)-1-suffix] {
		suffix++
	}

	aMid := aLines[prefix : len(aLines)-suffix]
	bMid := bLines[prefix : len(bLines)-suffix]

	if len(aMid)*len(bMid) > maxLCSCells {
		res.Truncated = true
		res.RemovedLines = len(aMid)
		res.AddedLines = len(bMid)
		var sb strings.Builder
		sb.WriteString("--- upstream-baseline\n+++ upstream-latest\n")
		sb.WriteString(fmt.Sprintf("@@ -%d,%d +%d,%d @@ (文件较大，仅展示差异区间预览)\n",
			prefix+1, len(aMid), prefix+1, len(bMid)))
		const maxPreview = 40
		for i := 0; i < len(aMid) && i < maxPreview; i++ {
			sb.WriteString("-" + aMid[i] + "\n")
		}
		if len(aMid) > maxPreview {
			sb.WriteString(fmt.Sprintf("... (省略 %d 行删除)\n", len(aMid)-maxPreview))
		}
		for i := 0; i < len(bMid) && i < maxPreview; i++ {
			sb.WriteString("+" + bMid[i] + "\n")
		}
		if len(bMid) > maxPreview {
			sb.WriteString(fmt.Sprintf("... (省略 %d 行新增)\n", len(bMid)-maxPreview))
		}
		res.Unified = sb.String()
		return res
	}

	type diffOp struct {
		kind byte // ' ', '-', '+'
		text string
		oldN int
		newN int
	}

	m, n := len(aMid), len(bMid)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if aMid[i] == bMid[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	ops := make([]diffOp, 0, len(aLines)+len(bLines))
	// Context before changed middle
	ctxStart := prefix - diffContext
	if ctxStart < 0 {
		ctxStart = 0
	}
	for i := ctxStart; i < prefix; i++ {
		ops = append(ops, diffOp{kind: ' ', text: aLines[i], oldN: i + 1, newN: i + 1})
	}
	i, j := 0, 0
	for i < m && j < n {
		if aMid[i] == bMid[j] {
			ops = append(ops, diffOp{kind: ' ', text: aMid[i], oldN: prefix + i + 1, newN: prefix + j + 1})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			ops = append(ops, diffOp{kind: '-', text: aMid[i], oldN: prefix + i + 1, newN: prefix + j + 1})
			res.RemovedLines++
			i++
		} else {
			ops = append(ops, diffOp{kind: '+', text: bMid[j], oldN: prefix + i + 1, newN: prefix + j + 1})
			res.AddedLines++
			j++
		}
	}
	for i < m {
		ops = append(ops, diffOp{kind: '-', text: aMid[i], oldN: prefix + i + 1, newN: prefix + j + 1})
		res.RemovedLines++
		i++
	}
	for j < n {
		ops = append(ops, diffOp{kind: '+', text: bMid[j], oldN: prefix + i + 1, newN: prefix + j + 1})
		res.AddedLines++
		j++
	}
	// Context after changed middle
	ctxEnd := suffix
	if ctxEnd > diffContext {
		ctxEnd = diffContext
	}
	aTailStart := len(aLines) - suffix
	bTailStart := len(bLines) - suffix
	for k := 0; k < ctxEnd; k++ {
		ops = append(ops, diffOp{kind: ' ', text: aLines[aTailStart+k], oldN: aTailStart + k + 1, newN: bTailStart + k + 1})
	}

	// Group changed ops into hunks with context lines
	var sb strings.Builder
	sb.WriteString("--- upstream-baseline\n+++ upstream-latest\n")

	type span struct{ start, end int }
	var spans []span
	for idx, op := range ops {
		if op.kind == ' ' {
			continue
		}
		s := idx - diffContext
		if s < 0 {
			s = 0
		}
		e := idx + diffContext + 1
		if e > len(ops) {
			e = len(ops)
		}
		if len(spans) > 0 && s <= spans[len(spans)-1].end {
			if e > spans[len(spans)-1].end {
				spans[len(spans)-1].end = e
			}
		} else {
			spans = append(spans, span{start: s, end: e})
		}
	}

	for _, sp := range spans {
		oldStart, newStart := ops[sp.start].oldN, ops[sp.start].newN
		oldCount, newCount := 0, 0
		for k := sp.start; k < sp.end; k++ {
			switch ops[k].kind {
			case ' ':
				oldCount++
				newCount++
			case '-':
				oldCount++
			case '+':
				newCount++
			}
		}
		sb.WriteString(fmt.Sprintf("@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount))
		for k := sp.start; k < sp.end; k++ {
			sb.WriteByte(ops[k].kind)
			sb.WriteString(ops[k].text)
			sb.WriteByte('\n')
			if sb.Len() > maxUnifiedLen {
				sb.WriteString("... (差异输出已截断)\n")
				res.Truncated = true
				res.Unified = sb.String()
				return res
			}
		}
	}

	res.Unified = sb.String()
	return res
}
