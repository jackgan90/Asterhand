package conversation

func (s *Service) hasQueuedOrActiveSendLocked(convID string) bool {
	for _, slot := range s.slots {
		if slot.active != nil && slot.active.Turn.Conversation == convID && slot.active.Turn.Delivery != "rejected" {
			return true
		}
		for _, entry := range slot.queue {
			if entry.item.Kind == "send" && entry.item.Conversation == convID {
				return true
			}
		}
	}
	return false
}

func (s *Service) queuedFirstTextLocked(convID string) string {
	for _, slot := range s.slots {
		for _, entry := range slot.queue {
			if entry.item.Kind == "send" && entry.item.Conversation == convID && entry.request.Text != "" {
				return entry.request.Text
			}
		}
	}
	return ""
}

type listViewSnapshot struct {
	queuedSend    map[string]bool
	queuedPreview map[string]string
	titlePending  map[string]bool
}

func (s *Service) hasTitleJobLocked(convID string) bool {
	if s.titleInFlight[convID] || s.titleBackfillInFlight[convID] {
		return true
	}
	if _, ok := s.titleSummaryQueued[convID]; ok {
		return true
	}
	_, ok := s.titleBackfillQueued[convID]
	return ok
}

func (s *Service) conversationSnapshot(convID string) (Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.catalog.conversation(convID)
	if err != nil {
		return Conversation{}, err
	}
	conv := item.Conversation
	conv.TitlePending = s.hasTitleJobLocked(conv.ID)
	return conv, nil
}

func (s *Service) listSnapshotLocked() listViewSnapshot {
	snap := listViewSnapshot{
		queuedSend:    map[string]bool{},
		queuedPreview: map[string]string{},
		titlePending:  map[string]bool{},
	}
	for id := range s.titleInFlight {
		snap.titlePending[id] = true
	}
	for id := range s.titleSummaryQueued {
		snap.titlePending[id] = true
	}
	for id := range s.titleBackfillInFlight {
		snap.titlePending[id] = true
	}
	for id := range s.titleBackfillQueued {
		snap.titlePending[id] = true
	}
	for _, slot := range s.slots {
		if slot.active != nil && slot.active.Turn.Delivery != "rejected" {
			snap.queuedSend[slot.active.Turn.Conversation] = true
		}
		for _, entry := range slot.queue {
			if entry.item.Kind != "send" {
				continue
			}
			id := entry.item.Conversation
			snap.queuedSend[id] = true
			if _, exists := snap.queuedPreview[id]; !exists {
				if preview := FallbackTitle(entry.request.Text); preview != "" {
					snap.queuedPreview[id] = preview
				}
			}
		}
	}
	return snap
}

func (snap listViewSnapshot) visible(record conversationRecord) bool {
	if record.Conversation.ActivitySeq > 0 {
		return true
	}
	if snap.queuedSend[record.Conversation.ID] {
		return true
	}
	if record.ActivityTracked {
		return record.HasActivity
	}
	return record.LatestOperation != ""
}

func (snap listViewSnapshot) decorate(conv Conversation) Conversation {
	if conv.Title == "" {
		if preview := snap.queuedPreview[conv.ID]; preview != "" {
			conv.Title = preview
			conv.TitleSource = TitleSourceFallback
		}
	}
	if snap.titlePending[conv.ID] {
		conv.TitlePending = true
	}
	return conv
}

func (s *Service) reconcileLegacyActivity() error {
	records, err := s.catalog.turns()
	if err != nil {
		return err
	}
	hasNonRejected := make(map[string]bool)
	hasRejected := make(map[string]bool)
	for _, record := range records {
		if record.Turn.Delivery == "rejected" {
			hasRejected[record.Turn.Conversation] = true
		} else {
			hasNonRejected[record.Turn.Conversation] = true
		}
	}
	var intents []queueIntent
	if err := s.catalog.store.List("chat-intent", &intents); err != nil {
		return err
	}
	for _, intent := range intents {
		if intent.Turn.Delivery == "rejected" {
			hasRejected[intent.Turn.Conversation] = true
		}
	}
	var convs []conversationRecord
	if err := s.catalog.store.List("chat-conversation", &convs); err != nil {
		return err
	}
	for _, item := range convs {
		if item.Version != catalogVersion || item.Conversation.Target.Node != s.catalog.nodeID || item.ActivityTracked {
			continue
		}
		id := item.Conversation.ID
		switch {
		case hasNonRejected[id]:
			item.ActivityTracked = true
			item.HasActivity = true
		case hasRejected[id]:
			item.ActivityTracked = true
			item.HasActivity = false
		default:
			continue
		}
		if err := s.catalog.saveConversation(item); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) markConversationActivityLocked(convID string, accepted bool, userText string) {
	item, err := s.catalog.conversation(convID)
	if err != nil {
		return
	}
	changed := !item.ActivityTracked || !item.HasActivity
	item.ActivityTracked = true
	item.HasActivity = true
	if accepted && item.Conversation.Title == "" && userText != "" {
		if fb := FallbackTitle(userText); fb != "" {
			item.Conversation.Title = fb
			item.Conversation.TitleSource = TitleSourceFallback
			changed = true
		}
	}
	if changed {
		_ = s.catalog.saveConversation(item)
	}
}
