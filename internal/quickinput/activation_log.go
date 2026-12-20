package quickinput

import (
	"log"
	"strconv"
	"time"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func logActivationHandoff(session string, request uint64, started time.Time, grantMicros int64, foreground uintptr, input uint32, result string) {
	log.Printf("quick_input_activation session=%s request=%d stage=handoff at_us=%d grant_elapsed_us=%d foreground=%#x input_tick=%d result=%s",
		session, request, started.UnixMicro(), grantMicros, foreground, input, result)
}

func logActivationTrace(session string, request uint64, trace *hostipc.ActivationTrace) {
	log.Printf("quick_input_activation session=%s request=%d stage=host_received at_us=%d first_show=%t",
		session, request, trace.ReceivedMicros, trace.FirstShow)
	for _, sample := range trace.Samples {
		result := ""
		if sample.Stage == hostipc.ActivationReturned || sample.Stage == hostipc.ActivationReorderReturned {
			result = " result=" + strconv.FormatBool(sample.Result)
		}
		log.Printf("quick_input_activation session=%s request=%d stage=%s at_us=%d hwnd=%#x visible=%t minimized=%t topmost=%t foreground=%#x foreground_pid=%d input_tick=%d related_hwnd=%#x hit=%#x hit_pid=%d hit_topmost=%t%s",
			session, request, sample.Stage, sample.AtMicros, sample.Window, sample.Visible, sample.Minimized, sample.Topmost,
			sample.Foreground, sample.ForegroundPID, sample.InputTick, sample.RelatedWindow, sample.Hit, sample.HitPID, sample.HitTopmost, result)
	}
}
