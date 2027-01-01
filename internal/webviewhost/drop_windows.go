//go:build windows

package webviewhost

import (
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"golang.org/x/sys/windows"
)

// Microsoft.Web.WebView2 1.0.2792.45, build/native/include/WebView2.h.
// Use the inherited slots in the SDK's C vtables. The generated Go wrappers
// omit inherited methods (notably the three methods before AdditionalObjects).
const (
	controller4IID      = "{97d418d5-a426-4e49-a151-e1a10f327d9e}"
	messageArgs2IID     = "{06fc7ab7-c90c-4297-9389-33ca01cf6d5e}"
	webFileIID          = "{f2c19559-6bc1-4583-a757-90021be9afec}"
	fileSystemHandleIID = "{c65100ac-0de2-5551-a362-23d9bd1d0e1f}"

	controller4PutAllowExternalDrop = 37 // Controller3 ends at put_BoundsMode (35).
	args2GetAdditionalObjects       = 6  // IUnknown + get_Source / get_WebMessageAsJson / TryGetWebMessageAsString.
	objectCollectionCount           = 3
	objectCollectionValueAt         = 4
	webFileGetPath                  = 3
	coreExecuteScript               = 29
)

func allowExternalDrop(controller *ComRef) error {
	ext, err := controller.Query(controller4IID)
	if err != nil {
		return err
	}
	defer ext.Release()
	return ext.Call(controller4PutAllowExternalDrop, 1)
}

// An ordinary postMessage may have no additional collection, or an empty
// collection. Never turn an invalid attached object into a plain JSON message.
func additionalFiles(args *ComRef, budget int) ([]string, error) {
	ext, err := args.Query(messageArgs2IID)
	if err != nil {
		return nil, err
	}
	defer ext.Release()
	var objects *ComRef
	if err := ext.Call(args2GetAdditionalObjects, uintptr(unsafe.Pointer(&objects))); err != nil || objects == nil {
		return nil, err
	}
	defer objects.Release()
	var count uint32
	if err := objects.Call(objectCollectionCount, uintptr(unsafe.Pointer(&count))); err != nil || count == 0 {
		return nil, err
	}
	if count > 256 {
		return nil, i18n.Err("err.desktop.drop_invalid")
	}
	paths := make([]string, 0, count)
	for i := range count {
		path, err := additionalFileAt(objects, i)
		if err != nil || path == "" || len(path) > budget {
			return nil, i18n.Err("err.desktop.drop_invalid")
		}
		budget -= len(path)
		paths = append(paths, path)
	}
	return paths, nil
}

func additionalFileAt(objects *ComRef, index uint32) (string, error) {
	var item *ComRef
	if err := objects.Call(objectCollectionValueAt, uintptr(index), uintptr(unsafe.Pointer(&item))); err != nil || item == nil {
		return "", i18n.Err("err.desktop.drop_invalid")
	}
	defer item.Release()
	file, err := item.Query(webFileIID)
	if err != nil {
		// FileSystemHandle is optional on newer runtimes. Probe only, never
		// request permissions, extract its path or grant JS a filesystem handle.
		if handle, probeErr := item.Query(fileSystemHandleIID); probeErr == nil {
			handle.Release()
		}
		return "", i18n.Err("err.desktop.drop_invalid")
	}
	defer file.Release()
	return file.BoundedText(webFileGetPath, 4*32768)
}

// InstallDropBridge connects trusted native file drops after document readiness.
// Only the host knows how to marshal File objects, and no path is sent to JS.
// Navigation, downloads and new windows are also blocked by the native events.
func (s *Surface) InstallDropBridge() error {
	if _, ok := s.role.(AdditionalObjectsHandler); !ok || s.closing || s.core == nil {
		return i18n.Err("err.desktop.drop_invalid")
	}
	current, err := s.core.Text(Wv2CoreGetSource)
	if err != nil || current != s.PageURL() {
		return i18n.Err("err.quickinput.invalid_origin")
	}
	script, _ := windows.UTF16PtrFromString(nativeDropScript)
	if err := s.core.Call(coreExecuteScript, uintptr(unsafe.Pointer(script)), 0); err != nil {
		return i18n.Wrap("err.desktop.drop_invalid", nil, err)
	}
	return nil
}

const nativeDropScript = `(() => {
  const bridge = window.chrome.webview;
  const notify = phase => bridge.postMessage({ kind: "native_drag", phase });
  const hasFiles = e => e.isTrusted && e.dataTransfer.types.includes("Files");
  let depth = 0;
  window.addEventListener("dragenter", e => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    if (++depth === 1) notify("enter");
  }, true);
  window.addEventListener("dragover", e => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "copy";
    notify("over");
  }, true);
  window.addEventListener("dragleave", e => {
    if (e.isTrusted && depth && --depth === 0) notify("leave");
  }, true);
  window.addEventListener("drop", e => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    depth = 0;
    const files = e.dataTransfer.files;
    if (!files.length) return notify("leave");
    bridge.postMessageWithAdditionalObjects({ kind: "native_drag", phase: "drop" }, files);
  }, true);
})();`
