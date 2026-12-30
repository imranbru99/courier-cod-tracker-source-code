(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  const digits = v => v.replace(/[০-৯]/g, d => '০১২৩৪৫৬৭৮৯'.indexOf(d));
  const lakh = n => n.toLocaleString('en-IN');
  const taka = p => (p < 0 ? '-' : '') + '৳' + lakh(Math.floor(Math.abs(p) / 100)) + (p % 100 ? '.' + String(Math.abs(p) % 100).padStart(2, '0') : '');

  // a form that moves money or parcels is sent once; the server also refuses a second copy
  $$('form[data-once]').forEach(f => f.addEventListener('submit', e => {
    if (f.dataset.sent) return e.preventDefault();
    if (e.defaultPrevented) return;
    f.dataset.sent = 1; $$('button', f).forEach(b => b.classList.add('off'));
    setTimeout(() => { delete f.dataset.sent; $$('button', f).forEach(b => b.classList.remove('off')); }, 8000);
  }));
  $$('[data-all]').forEach(b => b.onchange = () => $$('input[name="' + b.dataset.all + '"]', b.form).forEach(x => x.checked = b.checked));

  // price while booking
  const book = $('#book'), quote = $('#quote');
  if (book && quote) {
    let timer, run = 0;
    const ask = async () => {
      const f = new FormData(book), say = $('[data-q=say]', quote), dl = $('dl', quote), me = ++run;
      if (!f.get('zone')) return;
      const q = new URLSearchParams(['point', 'zone', 'weight', 'cod'].map(k => [k, f.get(k)]));
      try {
        const r = await (await fetch('/app/quote?' + q)).json();
        if (me !== run) return;
        say.hidden = !r.error; say.textContent = r.error || ''; dl.hidden = !!r.error;
        if (!r.error) for (const k in r) { const el = $('[data-q=' + k + ']', quote); if (el) el.textContent = r[k]; }
      } catch { say.hidden = false; say.textContent = 'No connection. The price is worked out when you book.'; }
    };
    book.addEventListener('input', () => { clearTimeout(timer); timer = setTimeout(ask, 250); }); ask();
  }

  // dispatch desk
  const desk = $('#desk');
  if (desk) {
    const count = () => {
      const on = $$('input[name=code]:checked', desk);
      $('#pickn').textContent = on.length; $('#pickcod').textContent = taka(on.reduce((s, x) => s + +x.dataset.cod, 0));
      $$('.zone', desk).forEach(z => { const all = $$('input[name=code]', z), n = all.filter(x => x.checked).length, g = $('[data-group]', z); g.checked = n > 0 && n === all.length; g.indeterminate = n > 0 && n < all.length; });
    };
    $$('[data-group]', desk).forEach(g => { g.onchange = () => { $$('input[name=code]', g.closest('.zone')).forEach(x => x.checked = g.checked && !('later' in x.dataset)); count(); }; });
    desk.addEventListener('change', count); count();
  }

  // counting bank notes
  const box = $('#count');
  if (box) {
    const sum = () => {
      let total = 0, any = false;
      $$('[data-note]', box).forEach(i => { const n = parseInt(digits(i.value) || 0, 10) || 0, v = n * i.dataset.note; if (i.value) any = true; total += v; i.closest('tr').querySelector('[data-sum]').textContent = v ? lakh(v) : ''; });
      const typed = box.counted.value; box.counted.disabled = any;
      const c = any ? total * 100 : Math.round(parseFloat(digits(typed).replace(/,/g, '')) * 100);
      $('#counted').textContent = isNaN(c) ? '৳0' : taka(c);
      const d = c - box.dataset.want, el = $('#diff'); el.textContent = isNaN(c) ? '–' : d ? taka(d) : 'None'; el.classList.toggle('err', d < 0);
      box.remark.required = !isNaN(d) && d !== 0;
    };
    box.addEventListener('input', sum); sum();
  }

  // scan screen: every code is sent in order, the box is ready for the next one at once
  const scan = $('#scan');
  if (scan) {
    const inp = scan.code, answer = $('#answer'), list = $('#scans'), n = { ok: 0, warn: 0, bad: 0 }; let queue = Promise.resolve(), audio;
    const beep = kind => { try { audio ||= new AudioContext(); const o = audio.createOscillator(), g = audio.createGain(); o.frequency.value = { ok: 1150, warn: 700, bad: 220 }[kind]; g.gain.value = .12; o.connect(g).connect(audio.destination); o.start(); o.stop(audio.currentTime + (kind === 'ok' ? .08 : .35)); } catch { /* no sound */ } };
    const show = (kind, r) => {
      answer.className = 'answer ' + kind; answer.replaceChildren(); const b = document.createElement('b'), s = document.createElement('span');
      b.textContent = kind === 'bad' ? 'STOP' : r.next || r.text; s.textContent = (r.code ? r.code + ': ' : '') + r.text + (r.zone ? '. ' + r.zone : ''); answer.append(b, s);
      n[kind]++; $('#okn').textContent = n.ok; $('#warnn').textContent = n.warn; $('#badn').textContent = n.bad;
      const li = document.createElement('li'); li.className = kind; [new Date().toTimeString().slice(0, 5), r.code, r.text + (r.zone ? ', ' + r.zone : ''), r.next || ''].forEach(t => { const x = document.createElement('span'); x.textContent = t; li.append(x); }); list.prepend(li); while (list.children.length > 60) list.lastChild.remove();
      beep(kind);
    };
    scan.onsubmit = e => {
      e.preventDefault(); const code = inp.value.trim(); inp.value = ''; inp.focus(); if (!code) return;
      const body = new URLSearchParams({ hub: scan.hub.value, mode: scan.mode.value, code, quick: '1' });
      queue = queue.then(async () => {
        try { const r = await fetch('/app/scan', { method: 'POST', body }); if (!r.ok || r.redirected) throw 0; const j = await r.json(); show(!j.ok ? 'bad' : j.warn ? 'warn' : 'ok', j); }
        catch { show('bad', { code, text: 'No answer from the server. Scan this parcel again.' }); }
      });
    };
    const hub = $('#scanhub'); if (hub) hub.onchange = () => location.href = '/app/scan?hub=' + hub.value;
    scan.mode.onchange = () => inp.focus();
    document.addEventListener('keydown', e => { if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !/^(INPUT|SELECT|TEXTAREA|BUTTON)$/.test(document.activeElement.tagName)) inp.focus(); });
  }
})();
