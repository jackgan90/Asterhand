package app

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/chatmedia"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
)

// The desktop and automation both edit an ordinary local draft. Selecting
// another node does not upload clipboard contents to that node.
func outgoingImageDraft(r conversation.Request) bool {
	switch r.Action {
	case "image_upload", "image_draft", "image_discard":
		return true
	case "image_read":
		return r.Conversation == ""
	}
	return false
}

func outgoingImageOwner(p model.Peer, roleID, caller string) string {
	if roleID == "" {
		roleID = wire.DefaultRole
	}
	return model.Hash([]string{"outgoing", p.ID, p.PairID, roleID, caller})
}

func incomingImageOwner(source, conversationID string) string {
	return model.Hash([]string{"incoming", source}) + "." + conversationID
}

func (a *App) ownsPeerConversation(source, id string) bool {
	var owner string
	return id != "" && a.Store.Get("chat-peer-owner", id, &owner) == nil && owner == source
}

func (a *App) editPeerDraft(ctx context.Context, p model.Peer, r conversation.Request) (conversation.Response, error) {
	remote := r.Target
	r.Target = a.Chat.Target()
	r.ImageOwner = outgoingImageOwner(p, remote.Role, r.ImageOwner)
	resp, err := a.Chat.Call(ctx, r)
	resp.Target = remote
	return resp, err
}

type peerImageHeader struct {
	DiscardIDs   []string `json:"discard_ids,omitempty"`
	Probe        bool     `json:"probe,omitempty"`
	Role         string   `json:"role_id,omitempty"`
	Conversation string   `json:"conversation_id"`
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Digest       string   `json:"sha256"`
	Size         int      `json:"size"`
}

type peerImageReply struct {
	Image conversation.Image  `json:"image"`
	Error *conversation.Error `json:"error,omitempty"`
}

func imageTransferFailed() error {
	// No message has been dispatched yet. The editor may restore the draft.
	return conversation.FailKey("image_transfer_failed", "err.chatimage.transfer")
}

func (a *App) sendPeerImages(ctx context.Context, p model.Peer, r conversation.Request) (conversation.Response, error) {
	empty := conversation.Response{Target: r.Target}
	owner := outgoingImageOwner(p, r.Target.Role, r.ImageOwner)
	files, err := a.Chat.OutboundImages(owner, r.ImageIDs)
	if err != nil {
		return empty, err
	}
	// The selected model or pairing may have changed while the user edited.
	hello, err := a.callPeerChat(ctx, p, conversation.Request{Target: r.Target, Action: "peer_hello"})
	if err != nil {
		if conversation.PublicError(err).Code == "unavailable" {
			return empty, imageTransferFailed()
		}
		return empty, err
	}
	if hello.RoleArchived {
		return empty, conversation.FailKey("role_archived", "err.conv.role_archived")
	}
	if !hello.CanSend {
		return empty, conversation.FailKey("unavailable", "err.conv.wire.unavailable")
	}
	if err := conversation.CheckImageInput(hello.Capabilities); err != nil {
		return empty, err
	}
	key := peerImageOperation{p.ID, p.PairID, r.Target.Role, r.Conversation, r.Operation}
	if !a.peerMedia.trackImages(key, owner, r.ImageIDs) {
		return empty, conversation.FailKey("busy", "err.quickinput.chat_reconcile_first")
	}
	r.ImageIDs = make([]string, len(files))
	for i, file := range files {
		image, err := a.uploadPeerImage(ctx, p, r.Target.Role, r.Conversation, file)
		if err != nil {
			a.peerMedia.forget(key)
			// No enqueue yet. Preserve completed originals for the next probe
			// on transport errors, transient contention and service restarts.
			switch conversation.PublicError(err).Code {
			case "invalid_image", "image_too_large", "model_no_vision", "unsupported", "forbidden", "rejected", "not_found", "invalid_request", "role_archived", "role_deleted":
				a.discardPeerUploads(ctx, p, r.Target.Role, r.Conversation, r.ImageIDs[:i])
			}
			return empty, err
		}
		r.ImageIDs[i] = image.ID
	}
	// Only this step queues a turn. A lost acknowledgement must be reconciled
	// using the original operation, exactly like a text-only message.
	resp, err := a.callPeerChat(ctx, p, r)
	if resp.Turn != nil && resp.Turn.Delivery == "rejected" {
		a.discardPeerUploads(ctx, p, r.Target.Role, r.Conversation, r.ImageIDs)
	} else if err != nil && resp.Turn == nil {
		code := conversation.PublicError(err).Code
		if code != "unavailable" && code != "unknown" {
			a.peerMedia.forget(key)
			a.discardPeerUploads(ctx, p, r.Target.Role, r.Conversation, r.ImageIDs)
		}
	}
	return resp, err
}

func (a *App) uploadPeerImage(ctx context.Context, p model.Peer, roleID, conv string, file chatmedia.File) (conversation.Image, error) {
	ctx, cancel := context.WithTimeout(ctx, wire.ImageUploadTimeout)
	defer cancel()
	m := file.Image
	header := peerImageHeader{Role: roleID, Conversation: conv, ID: m.ID, Name: m.Name, Digest: file.Hash, Size: m.Size, Probe: true}
	var probe peerImageReply
	if err := a.Peers.SendChatImage(ctx, p, header, strings.NewReader(""), 0, &probe); err != nil {
		return conversation.Image{}, imageTransferFailed()
	}
	if probe.Error != nil {
		return conversation.Image{}, probe.Error
	}
	if conversation.ValidID(probe.Image.ID) && probe.Image.Size == m.Size {
		return probe.Image, nil
	}
	header.Probe = false
	src, err := os.Open(file.Path)
	if err != nil {
		return conversation.Image{}, conversation.FailKey("invalid_image", "err.chatimage.invalid")
	}
	defer src.Close()
	var reply peerImageReply
	if err = a.Peers.SendChatImage(ctx, p, header, src, m.Size, &reply); err != nil {
		return conversation.Image{}, imageTransferFailed()
	}
	if reply.Error != nil {
		return conversation.Image{}, reply.Error
	}
	if !conversation.ValidID(reply.Image.ID) || reply.Image.Size != m.Size {
		return conversation.Image{}, conversation.FailKey("invalid_image", "err.chatimage.invalid")
	}
	return reply.Image, nil
}

func (a *App) receivePeerImage(w http.ResponseWriter, r *http.Request, p model.Peer) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	source := p.ID + "." + p.PairID
	if ok, _ := a.checkChatTurn(source, ""); !ok {
		send(w, http.StatusOK, peerImageReply{Error: conversation.PublicError(deniedChat())})
		return
	}
	const headerLimit = 4096
	body := bufio.NewReaderSize(http.MaxBytesReader(w, r.Body, chatmedia.MaxBytes+headerLimit), headerLimit)
	line, err := body.ReadSlice('\n')
	var header peerImageHeader
	if err != nil || json.Unmarshal(line, &header) != nil || !validPeerImageHeader(header, len(line), r.ContentLength) {
		send(w, http.StatusOK, peerImageReply{Error: conversation.PublicError(conversation.FailKey("invalid_image", "err.chatimage.invalid"))})
		return
	}
	if !a.ownsPeerConversation(source, header.Conversation) {
		send(w, http.StatusOK, peerImageReply{Error: conversation.PublicError(deniedChat())})
		return
	}
	if header.Role != "" {
		if !wire.ValidRoleID(header.Role) {
			send(w, http.StatusOK, peerImageReply{Error: conversation.PublicError(deniedChat())})
			return
		}
		if convRole, ok := a.conversationRoleID(header.Conversation); ok && convRole != header.Role {
			send(w, http.StatusOK, peerImageReply{Error: conversation.PublicError(deniedChat())})
			return
		}
	}
	if len(header.DiscardIDs) != 0 {
		a.Chat.DiscardPeerUploads(incomingImageOwner(source, header.Conversation), header.DiscardIDs)
		send(w, http.StatusOK, peerImageReply{})
		return
	}
	targetRole := header.Role
	if convRole, ok := a.conversationRoleID(header.Conversation); ok {
		targetRole = convRole
	}
	if targetRole == "" {
		targetRole = conversation.DefaultRole
	}
	roleSt := a.LookupRoleState(targetRole)
	if roleSt.Deleted || roleSt.Deleting {
		send(w, http.StatusOK, peerImageReply{Error: conversation.PublicError(conversation.FailKey("role_deleted", "err.conv.wrong_node_target"))})
		return
	}
	if !roleSt.Exists {
		send(w, http.StatusOK, peerImageReply{Error: conversation.PublicError(conversation.FailKey("wrong_target", "err.conv.wrong_node_target"))})
		return
	}
	if roleSt.Archived {
		send(w, http.StatusOK, peerImageReply{Error: conversation.PublicError(conversation.FailKey("role_archived", "err.conv.role_archived"))})
		return
	}
	if header.Probe {
		owner := incomingImageOwner(source, header.Conversation)
		image := a.Chat.StagedPeerImage(owner, header.ID, header.Name, header.Digest, header.Size)
		send(w, http.StatusOK, peerImageReply{Image: image})
		return
	}
	// Only an authorized, size-bounded image stream needs a longer deadline.
	control := http.NewResponseController(w)
	deadline := time.Now().Add(wire.ImageUploadTimeout)
	_ = control.SetReadDeadline(deadline)
	_ = control.SetWriteDeadline(deadline)
	owner := incomingImageOwner(source, header.Conversation)
	image, err := a.Chat.ReceivePeerImage(r.Context(), owner, header.Conversation, header.ID, header.Name, header.Digest, header.Size, body)
	if ok, _ := a.checkChatTurn(source, ""); !ok {
		if image.ID != "" {
			a.Chat.DiscardPeerUploads(owner, []string{image.ID})
		}
		err = deniedChat()
	} else if err == nil {
		if st := a.LookupRoleState(targetRole); st.Deleted || st.Deleting || !st.Exists || st.Archived {
			if image.ID != "" {
				a.Chat.DiscardPeerUploads(owner, []string{image.ID})
			}
			switch {
			case st.Deleted || st.Deleting:
				err = conversation.FailKey("role_deleted", "err.conv.wrong_node_target")
			case !st.Exists:
				err = conversation.FailKey("wrong_target", "err.conv.wrong_node_target")
			default:
				err = conversation.FailKey("role_archived", "err.conv.role_archived")
			}
		}
	}
	if err != nil {
		send(w, http.StatusOK, peerImageReply{Error: conversation.PublicError(err)})
		return
	}
	send(w, http.StatusOK, peerImageReply{Image: image})
}
