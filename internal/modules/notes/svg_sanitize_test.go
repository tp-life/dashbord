package notes

import (
	"strings"
	"testing"
)

func TestSanitizeSVG(t *testing.T) {
	t.Run("preserves safe vector geometry and internal refs", func(t *testing.T) {
		in := `<svg viewBox="0 0 200 100" width="200" height="100"><defs><marker id="arrow"><path d="M0 0 L10 5 L0 10 Z" fill="#3370ff"/></marker></defs><rect x="10" y="10" width="80" height="40" rx="8" fill="#eff6ff" stroke="#3370ff"/><line x1="90" y1="30" x2="180" y2="30" stroke="#3370ff" marker-end="url(#arrow)"/><text x="50" y="34">网关</text></svg>`
		got := SanitizeSVG(in)
		if !strings.Contains(got, `marker-end="url(#arrow)"`) || !strings.Contains(got, "网关") || !strings.Contains(got, `xmlns="http://www.w3.org/2000/svg"`) {
			t.Fatalf("unexpected sanitized svg: %s", got)
		}
	})

	t.Run("strips scripts foreignObject event handlers and external hrefs", func(t *testing.T) {
		in := `<svg onload="alert(1)" viewBox="0 0 100 100"><script>alert(1)</script><foreignObject><div>evil</div></foreignObject><image href="https://evil.example/a.png" width="10" height="10"/><image href="data:image/webp;base64,UklGRh4AAABXRUJQ" width="10" height="10"/><rect onclick="evil()" x="0" y="0" width="10" height="10" style="fill:red;background:url(https://evil.example/x)"/></svg>`
		got := SanitizeSVG(in)
		for _, bad := range []string{"onload", "onclick", "<script", "foreignObject", "evil.example", "alert(1)"} {
			if strings.Contains(got, bad) {
				t.Fatalf("expected %q to be stripped from svg: %s", bad, got)
			}
		}
		if !strings.Contains(got, "data:image/webp;base64,UklGRh4AAABXRUJQ") {
			t.Fatalf("expected safe compressed webp image to be preserved: %s", got)
		}
	})

	t.Run("rejects non-svg input", func(t *testing.T) {
		if got := SanitizeSVG(`<div>not svg</div>`); got != "" {
			t.Fatalf("expected empty output, got %q", got)
		}
	})

	t.Run("keeps embedded font subsets but no other data or remote CSS urls", func(t *testing.T) {
		in := `<svg viewBox="0 0 10 10"><defs><style class="style-fonts">
@font-face { font-family: Excalifont; src: url(data:font/woff2;base64,d09GMgABAAAAAA+/==); }
@font-face { font-family: Evil; src: url(https://evil.example/f.woff2); }
@font-face { font-family: Page; src: url(data:text/html;base64,PHNjcmlwdD4=); }</style></defs><text font-family="Excalifont">图</text></svg>`
		got := SanitizeSVG(in)
		if !strings.Contains(got, "url(data:font/woff2;base64,d09GMgABAAAAAA+/==)") {
			t.Fatalf("expected embedded font to be preserved: %s", got)
		}
		for _, bad := range []string{"evil.example", "text/html"} {
			if strings.Contains(got, bad) {
				t.Fatalf("expected %q to be stripped: %s", bad, got)
			}
		}
		if again := SanitizeSVG(got); again != got {
			t.Fatalf("sanitizing must be idempotent:\n%s\n%s", got, again)
		}
	})
}
