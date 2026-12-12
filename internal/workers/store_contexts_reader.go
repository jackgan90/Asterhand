package workers

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackgan90/Asterhand/internal/contexts"
)

type workerContextTurnRow struct {
	Turn       Turn
	PromptText string
	AnswerText string
}

type workerContextReadResult struct {
	Rows             []workerContextTurnRow
	HasExpired       bool
	HasSecretSkipped bool
	OmittedTurns     int
}

type rawSelectedContextTurn struct {
	turn      Turn
	promptRaw []byte
	inlineRaw []byte
	chunkRaw  []byte
	useFinal  bool
}

// ReadCompletedTurnsForContext reads a source worker's completed turns and
// retained prompt/final_answer bodies inside a single point-in-time read-only
// SQLite WAL snapshot (zero Store.mu contention with concurrent writers/Cancel,
// zero mixed-time pruning skew). It excludes secret-input turns, exports ONLY
// final_answer (never fallback_last_candidate_assistant_message), preserves the
// earliest usable prompt anchor plus newest completed turns up to limit, and
// runs secret redaction + clamping completely outside the DB transaction.
func (s *Store) ReadCompletedTurnsForContext(ctx context.Context, sourceWorkerID string, limit int) (workerContextReadResult, error) {
	if err := ctx.Err(); err != nil {
		return workerContextReadResult{}, err
	}
	if limit <= 0 || limit > maxWorkerContextTurns {
		limit = maxWorkerContextTurns
	}
	res, selected, err := s.readCompletedTurnsSnapshot(ctx, sourceWorkerID, limit)
	if err != nil {
		return workerContextReadResult{}, err
	}

	out := make([]workerContextTurnRow, 0, len(selected))
	for _, item := range selected {
		if err := ctx.Err(); err != nil {
			return workerContextReadResult{}, err
		}
		answerText := ""
		if item.useFinal {
			if len(item.inlineRaw) > 0 {
				answerText = string(item.inlineRaw)
			} else if len(item.chunkRaw) > 0 {
				// Run full secret redaction OUTSIDE SQLite transaction BEFORE
				// truncating to maxWorkerContextPerTurnB so PEM/secret closing markers stay intact.
				redacted := contexts.RedactText(string(item.chunkRaw))
				if len(redacted) > maxWorkerContextPerTurnB {
					redacted = redacted[:clampUTF8String(redacted, maxWorkerContextPerTurnB)]
				}
				answerText = redacted
			}
		}
		out = append(out, workerContextTurnRow{
			Turn:       item.turn,
			PromptText: string(item.promptRaw),
			AnswerText: answerText,
		})
	}
	res.Rows = out
	return res, nil
}

func (s *Store) readCompletedTurnsSnapshot(ctx context.Context, sourceWorkerID string, limit int) (workerContextReadResult, []rawSelectedContextTurn, error) {
	s.readMu.RLock()
	defer s.readMu.RUnlock()
	if err := ctx.Err(); err != nil {
		return workerContextReadResult{}, nil, err
	}
	if s.readDB == nil {
		return workerContextReadResult{}, nil, ErrStoreClosed
	}
	tx, err := s.readDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return workerContextReadResult{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var prunedCount int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(pruned_turns, 0) FROM worker_history_pruned WHERE worker_id=?`, sourceWorkerID).Scan(&prunedCount); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return workerContextReadResult{}, nil, err
	}
	res := workerContextReadResult{HasExpired: prunedCount > 0}
	selectedDesc, err := selectContextTurnsTx(ctx, tx, sourceWorkerID, limit, &res)
	if err != nil {
		return workerContextReadResult{}, nil, err
	}
	selected := make([]rawSelectedContextTurn, 0, len(selectedDesc))
	for _, m := range selectedDesc {
		if err := ctx.Err(); err != nil {
			return workerContextReadResult{}, nil, err
		}
		promptRaw, inlineRaw, chunkRaw, err := readSingleTurnContextBodiesTx(ctx, tx, m.turnID, m.useFinal)
		if err != nil {
			return workerContextReadResult{}, nil, err
		}
		selected = append(selected, rawSelectedContextTurn{
			turn:      m.turn,
			promptRaw: promptRaw,
			inlineRaw: inlineRaw,
			chunkRaw:  chunkRaw,
			useFinal:  m.useFinal,
		})
	}
	return res, selected, nil
}

type contextTurnMeta struct {
	turnID   string
	turn     Turn
	useFinal bool
}

// Read metadata newest first, reserving one place for the oldest usable prompt.
// The caller reads the chosen bodies in this same read-only transaction.
func selectContextTurnsTx(ctx context.Context, tx *sql.Tx, sourceWorkerID string, limit int, res *workerContextReadResult) ([]contextTurnMeta, error) {
	recentDesc := make([]contextTurnMeta, 0, limit)
	var earliestAnchor *contextTurnMeta

	rows, err := tx.QueryContext(ctx, `
		SELECT t.turn_id, t.turn_seq, t.body,
		       COALESCE(LENGTH(p.body), 0),
		       CASE WHEN TRIM(CAST(COALESCE(p.body, X'') AS TEXT), ' ' || char(9, 10, 13)) <> '' THEN 1 ELSE 0 END,
		       COALESCE(r.byte_len, 0),
		       COALESCE(LENGTH(r.body), 0)
		FROM turns t
		LEFT JOIN turn_prompts p ON p.turn_id = t.turn_id
		LEFT JOIN turn_results r ON r.turn_id = t.turn_id
		WHERE t.worker_id=? AND t.state=?
		ORDER BY CASE WHEN t.turn_seq > 0 THEN 0 ELSE 1 END ASC, t.turn_seq DESC, t.started_at DESC, t.turn_id DESC`,
		sourceWorkerID, TurnCompleted,
	)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		var (
			id             string
			seq            int
			turnBody       []byte
			promptLen      int
			hasPromptTrim  int
			resTotal       int
			resInlineBytes int
		)
		if err := rows.Scan(&id, &seq, &turnBody, &promptLen, &hasPromptTrim, &resTotal, &resInlineBytes); err != nil {
			rows.Close()
			return nil, err
		}
		t, err := decodeTurnRow(seq, turnBody)
		if err != nil {
			rows.Close()
			return nil, err
		}
		if t.HasSecretInput {
			res.HasSecretSkipped = true
			continue
		}
		if t.PromptBytes > 0 && promptLen == 0 {
			res.HasExpired = true
		}
		isFinal := t.AnswerAvailable && t.AnswerSource == AnswerSourceFinal
		if isFinal && resInlineBytes == 0 && resTotal == 0 && t.ResultBytes > 0 {
			res.HasExpired = true
		}
		hasPrompt := hasPromptTrim != 0
		hasAnswer := isFinal && (resInlineBytes > 0 || resTotal > 0)
		if !hasPrompt && !hasAnswer {
			continue
		}
		mr := contextTurnMeta{turnID: id, turn: t, useFinal: hasAnswer}
		if len(recentDesc) < limit {
			recentDesc = append(recentDesc, mr)
		} else {
			res.OmittedTurns++
			if hasPrompt {
				cp := mr
				earliestAnchor = &cp
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	selectedDesc := recentDesc
	if earliestAnchor != nil && len(selectedDesc) >= limit && limit > 1 {
		selectedDesc = append(selectedDesc[:limit-1], *earliestAnchor)
	}
	for l, r := 0, len(selectedDesc)-1; l < r; l, r = l+1, r-1 {
		selectedDesc[l], selectedDesc[r] = selectedDesc[r], selectedDesc[l]
	}
	return selectedDesc, nil
}

func readSingleTurnContextBodiesTx(ctx context.Context, tx *sql.Tx, turnID string, wantAnswer bool) (promptRaw, inlineRaw, chunkRaw []byte, err error) {
	if qErr := tx.QueryRowContext(ctx, `SELECT body FROM turn_prompts WHERE turn_id=?`, turnID).Scan(&promptRaw); qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
		return nil, nil, nil, qErr
	}
	promptRaw = append([]byte(nil), promptRaw...)
	if !wantAnswer {
		return promptRaw, nil, nil, nil
	}
	var resTotal int
	if qErr := tx.QueryRowContext(ctx, `SELECT byte_len, body FROM turn_results WHERE turn_id=?`, turnID).Scan(&resTotal, &inlineRaw); qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
		return nil, nil, nil, qErr
	}
	if len(inlineRaw) > 0 {
		return promptRaw, append([]byte(nil), inlineRaw...), nil, nil
	}
	if resTotal <= 0 {
		return promptRaw, nil, nil, nil
	}
	rows, qErr := tx.QueryContext(ctx, `SELECT body FROM turn_result_chunks WHERE turn_id=? ORDER BY chunk_idx ASC`, turnID)
	if qErr != nil {
		return nil, nil, nil, qErr
	}
	defer rows.Close()
	buf := make([]byte, 0, min(resTotal, 32<<10))
	const hardCap = MaxResultBytes + (64 << 10)
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		var chunk []byte
		if err := rows.Scan(&chunk); err != nil {
			return nil, nil, nil, err
		}
		if len(buf)+len(chunk) > hardCap {
			rem := hardCap - len(buf)
			if rem > 0 {
				buf = append(buf, chunk[:clampUTF8Bytes(chunk, rem)]...)
			}
			break
		}
		buf = append(buf, chunk...)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	return promptRaw, nil, buf, nil
}
