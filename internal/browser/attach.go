package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// attachJS puts one file into a file input, as a person choosing it would: the input is the numbered element, a file
// input inside it or near it (a photo button usually stands for a hidden one), or the page's first that takes images.
// It answers the host it acted on, or an error.
const attachJS = `((ref, name, mime, b64, host) => {
  if (host && location.hostname.replace(/^www\./, '') !== host && !location.hostname.endsWith('.' + host)) return { err: 'the page is on ' + location.hostname + ', not ' + host };
  const isFile = e => e && e.tagName === 'INPUT' && e.type === 'file';
  const takesImages = e => !e.accept || /image|\.(png|jpe?g|gif|webp)/i.test(e.accept);
  const pick = root => { if (!root) return null; const all = [...root.querySelectorAll('input[type=file]')]; return all.find(takesImages) || all[0] || null; };
  let input = null;
  if (ref) {
    const el = document.querySelector('[data-tal-ref="' + ref + '"]');
    if (!el) return { err: 'stale' };
    input = isFile(el) ? el : (pick(el) || pick(el.closest('form, [role=dialog], dialog, section, article')) || (el.htmlFor && document.getElementById(el.htmlFor)));
  }
  input = isFile(input) ? input : pick(document);
  if (!input) return { err: 'there is no file input on the page: open the post box (and its photo or media button) first' };
  const bytes = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
  const dt = new DataTransfer();
  dt.items.add(new File([bytes], name, { type: mime }));
  input.files = dt.files;
  input.dispatchEvent(new Event('input', { bubbles: true }));
  input.dispatchEvent(new Event('change', { bubbles: true }));
  return { ok: input.files.length === 1 };
})`

// AttachFile puts a file into a file input of the page (see attachJS), only while the page is on host (or a part of
// it) when host is given. ref 0 lets the page's own file input be found.
func (p *Page) AttachFile(ctx context.Context, ref int, name, mime string, data []byte, host string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.touch()
	args, _ := json.Marshal([]any{ref, name, mime, base64.StdEncoding.EncodeToString(data), strings.ToLower(host)})
	var r *struct {
		OK  bool   `json:"ok"`
		Err string `json:"err"`
	}
	if err := p.eval(ctx, attachJS+"(..."+string(args)+")", &r); err != nil {
		return err
	}
	switch {
	case r == nil:
		return errors.New("the page did not answer")
	case r.Err == "stale":
		return ErrStale
	case r.Err != "":
		return fmt.Errorf("nothing was attached: %s", r.Err)
	case !r.OK:
		return errors.New("the page did not take the file")
	}
	return nil
}
