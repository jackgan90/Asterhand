package wire

import (
	"strings"
	"testing"
)

func TestFileTransferScopesAndVariants(t *testing.T) {
	id, conv := "file_1234567890abcdef", "conversation_1234567890"
	target := Target{Node: "node_1234567890abcdef", Role: DefaultRole}
	for _, tc := range []struct {
		action, conv string
		transfer     ImageTransfer
		valid        bool
	}{
		{"file_upload", "", ImageTransfer{Name: "空文件.txt", Final: true}, true},
		{"file_upload", "", ImageTransfer{Name: "sample.mp4", Size: MaxFileSize, Data: "AA=="}, true},
		{"file_upload", "", ImageTransfer{Name: "sample.mp4", Size: MaxFileSize + 1, Data: "AA=="}, false},
		{"file_upload", "", ImageTransfer{Name: "sample.mp4", Size: 3, Data: "AA==", SHA256: strings.Repeat("x", 64)}, false},
		{"file_upload", "", ImageTransfer{ID: id}, true},
		{"file_read", conv, ImageTransfer{ID: id, Variant: "file", Offset: MaxFileSize}, true},
		{"file_read", conv, ImageTransfer{ID: id, Variant: "preview"}, false},
		{"image_read", conv, ImageTransfer{ID: id, Variant: "original"}, false},
		{"file_read", "", ImageTransfer{ID: "image_1234567890", Variant: "file"}, false},
		{"file_read", conv, ImageTransfer{ID: id, Variant: "file", Mip: 1}, false},
		{"file_sync", conv, ImageTransfer{ID: id, Offset: 2 << 20}, true},
		{"file_sync", "", ImageTransfer{ID: id}, false},
		{"file_sync", conv, ImageTransfer{ID: id, Data: "AA=="}, false},
		{"file_cancel", conv, ImageTransfer{ID: id}, true},
		{"file_cancel", conv, ImageTransfer{ID: id, Offset: 1}, false},
	} {
		r := Request{Action: tc.action, Conversation: tc.conv, Target: target, Transfer: &tc.transfer}
		if err := r.Validate(); (err == nil) != tc.valid {
			t.Errorf("%s %+v got %v", tc.action, tc.transfer, err)
		}
	}
}

func TestFileNameMustBeDisplayOnly(t *testing.T) {
	for _, name := range []string{"", "..", ".", "bad.txt ", "folder/a", "C:\\tmp\\a", "a:tag", "bad\nname",
		"spoof\u202emp4.exe", strings.Repeat("文", 67), "con.txt", "COM1 .zip", "aux.a.zip", "lpt².bin", "CONOUT$"} {
		if ValidFileName(name) {
			t.Errorf("accepted %q", name)
		}
	}
	if !ValidFileName("实验 & 图表（2）.xls") {
		t.Fatal("valid filename rejected")
	}
}
