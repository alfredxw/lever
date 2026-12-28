package textgen

import "testing"

func TestParseRecapReply(t *testing.T) {
	t.Run("structured json", func(t *testing.T) {
		res, err := ParseRecapReply("```json\n{\"ask\":\"Fix flaky sync tests\",\"recap\":\"Patched the reconnect handler and verified unit tests; waiting for your review.\"}\n```")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if res.Ask != "Fix flaky sync tests" {
			t.Fatalf("unexpected ask: %q", res.Ask)
		}
		if res.Recap != "Patched the reconnect handler and verified unit tests; waiting for your review." {
			t.Fatalf("unexpected recap: %q", res.Recap)
		}
	})

	t.Run("plain two line fallback", func(t *testing.T) {
		res, err := ParseRecapReply("Ask: 排查移动端重连延迟\nRecap: 已定位到队列等待定时器并改为重连立即触发，下一步需真机回归。")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if res.Ask != "排查移动端重连延迟" {
			t.Fatalf("unexpected ask: %q", res.Ask)
		}
		if res.Recap != "已定位到队列等待定时器并改为重连立即触发，下一步需真机回归。" {
			t.Fatalf("unexpected recap: %q", res.Recap)
		}
	})

	t.Run("strips none ask", func(t *testing.T) {
		res, err := ParseRecapReply(`{"ask":"none","recap":"Build is green and ready to merge."}`)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if res.Ask != "" || res.Recap != "Build is green and ready to merge." {
			t.Fatalf("unexpected result: %+v", res)
		}
	})
}
