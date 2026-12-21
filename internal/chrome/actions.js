// 크롬 탭에서 동작을 차례로 하는 고정 코드다. Gemini가 준 값은 __INPUT__ 자리에 JSON 글자로만 들어온다.
// 크롬 창이 화면에 안 보이면 탭이 그림을 안 그려서 진짜 마우스와 키보드가 안 들어간다. 그때는 페이지 안에서 부른다.
async (page) => {
  const input = JSON.parse(__INPUT__);
  const out = { done: 0, dialogs: [] };
  const fail = (code, message) => Object.assign(new Error(message), { code });
  const visible = (l) => l.filter({ visible: true });

  // 뒤에 있는 탭은 진짜로 한 번 누르고 나면 1초에 한 장쯤만 그린다. 안 보이면 한 장도 안 그린다(실측).
  // smooth는 진짜 누르기가 빨리 되는지, shown은 느려도 되기는 하는지다.
  const frames = (count, limit) => page.evaluate(([count, limit]) => Promise.race([
    new Promise((r) => { const next = (n) => requestAnimationFrame(() => (n > 1 ? next(n - 1) : r(true))); next(count); }),
    new Promise((r) => setTimeout(() => r(false), limit)),
  ]), [count, limit]).catch(() => false);
  const smooth = () => frames(2, 300);
  const shown = () => frames(1, 1500);
  // 진짜 마우스와 키보드를 쓸지 정한다. 꼭 진짜여야 하는데 안 보이면 멈춘다.
  const useReal = async (a) => {
    if (!a.real) return smooth();
    if (await shown()) return true;
    throw fail('HIDDEN', 'Chrome is not visible on the screen');
  };

  // 확인 창이 뜨면 도우미가 답을 끊는다. 뜨기 전에 받아서 취소하고 무엇을 물었는지 적는다.
  const hook = () => Promise.all(page.frames().map((f) => f.evaluate(() => {
    if (window.__geminiAsk) return;
    const old = { alert: window.alert, confirm: window.confirm, prompt: window.prompt };
    const log = [];
    window.__geminiAsk = { log, undo() { Object.assign(window, old); delete window.__geminiAsk; } };
    window.alert = (m) => { log.push('alert: ' + m); };
    window.confirm = (m) => { log.push('confirm: ' + m); return false; };
    window.prompt = (m) => { log.push('prompt: ' + m); return null; };
  }).catch(() => {})));
  const unhook = async () => {
    const logs = await Promise.all(page.frames().map((f) => f.evaluate(() => {
      const ask = window.__geminiAsk;
      if (!ask) return [];
      ask.undo();
      return ask.log.map((m) => m.slice(0, 300));
    }).catch(() => [])));
    out.dialogs.push(...logs.flat());
    return logs.flat().some((m) => !m.startsWith('alert')); // 그냥 알리는 글은 멈출 까닭이 아니다
  };

  // 비밀번호, 카드 번호, 인증 번호 칸인지. 여기에는 쓰지도 않고, 적힌 값을 내보내지도 않는다.
  const isSecret = (e) => {
    const i = e.matches('input, textarea') ? e : e.querySelector('input, textarea') || e;
    const about = [i.name, i.id, i.getAttribute('aria-label'), i.placeholder, ...[...(i.labels || [])].map((l) => l.textContent)].join(' ');
    return i.type === 'password' || /(^|\s)(cc-|one-time-code|current-password|new-password)/.test(i.autocomplete || '')
      || /passw|card.?num|\b(cvc|cvv|ccnum|otp)\b|비밀번호|암호(?!화)|카드.?번호|인증.?번호/i.test(about);
  };

  // 따라오는 통신이 끝나고 조용해질 때까지 기다린다. 계속 통신하는 페이지는 3초만 본다.
  const pending = new Set();
  let lastBusy = 0;
  const began = (r) => {
    if (!['document', 'stylesheet', 'script', 'xhr', 'fetch'].includes(r.resourceType())) return;
    pending.add(r);
    lastBusy = Date.now();
  };
  const ended = (r) => { if (pending.delete(r)) lastBusy = Date.now(); };
  // 탭은 다음 부름에도 이어 쓰므로 끝날 때 모두 뗀다.
  const listeners = [['request', began], ['requestfinished', ended], ['requestfailed', ended]];
  for (const [name, fn] of listeners) page.on(name, fn);
  const settle = async () => {
    const start = Date.now();
    await page.waitForLoadState('load', { timeout: 3000 }).catch(() => {});
    while (Date.now() - start < 3000 && (pending.size || Date.now() - Math.max(start, lastBusy) < 300)) await page.waitForTimeout(50);
  };

  // 페이지 글. 비밀 칸에 적힌 값은 여기서 지워, 이 코드 밖으로 나가지 않게 한다. 확인하지 못한 칸도 지운다.
  const read = async () => {
    const lines = (await page.ariaSnapshot({ mode: 'ai' })).split('\n');
    // 이름에 : 같은 글자가 있으면 줄 앞에 따옴표가 붙는다.
    const field = /^(\s*)- ['"]?(?:textbox|searchbox|combobox|spinbutton)\b.*?\[ref=(\w+)\][^:]*:/;
    const refs = [...new Set(lines.map((l) => l.match(field)?.[2]).filter(Boolean))];
    const secret = new Set();
    await Promise.all(refs.map(async (ref) => {
      if (await page.locator('aria-ref=' + ref).evaluate(isSecret, null, { timeout: 2000 }).catch(() => true)) secret.add(ref);
    }));
    const kept = [];
    let inside = -1;
    for (const line of lines) {
      const depth = line.search(/\S/);
      if (inside >= 0 && depth > inside) continue;
      inside = -1;
      const m = line.match(field);
      if (m && secret.has(m[2])) {
        inside = depth;
        kept.push(m[0] + ' <hidden>');
      } else kept.push(line);
    }
    return { url: page.url(), title: await page.title().catch(() => ''), text: kept.join('\n') };
  };

  const pressable = ['button', 'link', 'menuitem', 'tab', 'checkbox', 'radio', 'option', 'switch', 'menuitemcheckbox',
    'menuitemradio', 'treeitem', 'combobox', 'textbox', 'searchbox', 'spinbutton', 'slider', 'gridcell'];
  const typable = ['textbox', 'searchbox', 'combobox', 'spinbutton'];
  const union = (list) => list.reduce((a, b) => a.or(b));
  const candidates = (name, roles) => {
    const steps = [];
    for (const exact of [true, false]) {
      steps.push(union(roles.map((r) => page.getByRole(r, { name, exact }))));
      steps.push(roles === typable
        ? page.getByLabel(name, { exact }).or(page.getByPlaceholder(name, { exact }))
        : page.getByText(name, { exact }).or(page.getByTitle(name, { exact })));
    }
    return steps.map(visible);
  };
  // 방금 열린 화면은 조금 늦게 나타날 수 있어 3초까지 기다린다.
  const find = async (target, roles) => {
    const ref = /^(f\d+)?e\d+$/.test(target);
    const steps = ref ? [page.locator('aria-ref=' + target)] : candidates(target, roles);
    for (let waited = 0; ; waited += 150) {
      for (const l of steps) {
        const n = await l.count();
        if (n === 1) return l;
        if (n > 1) throw fail('AMBIGUOUS', `${n} elements are named "${target}". Nothing was pressed. Use the ref of the right one from the page text`);
      }
      if (ref || waited >= 3000) break;
      await page.waitForTimeout(150);
    }
    throw fail('NOT_FOUND', ref ? `there is no element ${target} now; the page changed. Use a ref from the latest page text`
      : `nothing named "${target}" is visible on the page`);
  };

  // 누른 뒤 무엇이라도 달라졌는지 본다. 숨은 탭에서는 눌렀다고 하고도 안 눌릴 때가 있다.
  const watch = async (l) => {
    const url = page.url();
    let busy = 0;
    const onRequest = () => { busy++; };
    const onMove = (f) => { if (f === page.mainFrame()) busy++; };
    page.on('request', onRequest);
    page.on('framenavigated', onMove);
    const look = () => l.evaluate((e) => [e.checked, e.value, e.open, document.activeElement === e].join()).catch(() => 'gone');
    await page.evaluate(() => {
      const seen = window.__geminiSeen = { n: 0 };
      seen.stop = new MutationObserver((list) => { seen.n += list.length; });
      seen.stop.observe(document, { subtree: true, childList: true, attributes: true, characterData: true });
    }).catch(() => {});
    const before = (await look()).split(',').slice(0, 3).join();
    return async () => {
      let changed = false;
      for (let t = 0; t < 700 && !changed; t += 50) {
        const n = await page.evaluate(() => (window.__geminiSeen ? window.__geminiSeen.n : 1) + (window.__geminiAsk ? window.__geminiAsk.log.length : 0)).catch(() => 1);
        changed = busy > 0 || n > 0 || page.url() !== url || (await look()).split(',').slice(0, 3).join() !== before;
        if (!changed) await page.waitForTimeout(50);
      }
      page.off('request', onRequest);
      page.off('framenavigated', onMove);
      await page.evaluate(() => { window.__geminiSeen?.stop.disconnect(); delete window.__geminiSeen; }).catch(() => {});
      await page.waitForLoadState('domcontentloaded', { timeout: 10000 }).catch(() => {});
      return changed;
    };
  };

  const again = (real) => (real ? '' : '. Some pages only accept a real mouse or keyboard. If doing it again cannot do harm, send this one action again with "real": true');

  const acts = {
    async open(a) {
      if (!/^https?:\/\//i.test(a.url)) throw fail('BAD_URL', 'only http and https pages can be opened');
      await page.goto(a.url, { waitUntil: 'domcontentloaded', timeout: 20000 });
      await page.waitForLoadState('load', { timeout: 2500 }).catch(() => {});
    },
    async back() {
      await page.goBack({ waitUntil: 'domcontentloaded', timeout: 10000 });
    },
    async click(a) {
      const l = await find(a.target, pressable);
      if (!(await l.isEnabled({ timeout: 1000 }).catch(() => true))) throw fail('DISABLED', `"${a.target}" is disabled right now`);
      const real = await useReal(a);
      const changed = await watch(l);
      // 새 탭으로 열리는 링크는 숨은 채로는 따라갈 수 없어 같은 탭에서 연다.
      await l.evaluate((e) => { const link = e.closest('a[target]'); if (link) link.target = '_self'; });
      if (real) await l.click({ timeout: 8000 });
      else await l.evaluate((e) => {
        const box = e.getBoundingClientRect();
        const at = { bubbles: true, cancelable: true, composed: true, button: 0, clientX: box.x + box.width / 2, clientY: box.y + box.height / 2 };
        // 누름과 뗌을 보고 열리는 메뉴가 많다.
        for (const [type, buttons] of [['down', 1], ['up', 0]]) {
          e.dispatchEvent(new PointerEvent('pointer' + type, { ...at, buttons, pointerType: 'mouse', isPrimary: true, pointerId: 1 }));
          e.dispatchEvent(new MouseEvent('mouse' + type, { ...at, buttons }));
          if (type === 'down') e.focus?.();
        }
        e.click();
      });
      if (!(await changed())) {
        out.done++;
        throw fail('NO_CHANGE', `pressing "${a.target}" changed nothing on the page` + again(real));
      }
    },
    async fill(a) {
      const l = await find(a.target, typable);
      if (await l.evaluate(isSecret)) throw fail('USER_STEP', `"${a.target}" is a password, card or verification code field. Do not fill it; ask the user to type it themselves in Chrome`);
      await l.fill(a.text, { timeout: 4000 });
      const now = await l.inputValue({ timeout: 1000 }).catch(() => a.text);
      if (now.replace(/\r/g, '') !== a.text.replace(/\r/g, '')) throw fail('CHANGED_TEXT', `the field now holds "${now.slice(0, 100)}" instead of the text you sent`);
    },
    async select(a) {
      const l = await find(a.target, ['combobox', 'listbox']);
      if (!(await l.evaluate((e) => e.matches('select')))) throw fail('NOT_A_SELECT', `"${a.target}" is not a plain list. Click it, then click the option`);
      await l.selectOption({ label: a.option }, { timeout: 1500 }).catch(() => l.selectOption(a.option, { timeout: 1500 }))
        .catch(() => { throw fail('NOT_FOUND', `"${a.target}" has no option "${a.option}"`); });
    },
    async enter(a) {
      const l = await find(a.target, typable);
      const real = await useReal(a);
      const changed = await watch(l);
      if (real) await l.press('Enter', { timeout: 8000 });
      else {
        await l.evaluate((e) => {
          const key = (type) => e.dispatchEvent(new KeyboardEvent(type, { key: 'Enter', code: 'Enter', keyCode: 13, which: 13, bubbles: true, cancelable: true }));
          e.focus();
          const go = key('keydown') && key('keypress');
          if (go && e.form && !e.matches('textarea')) e.form.requestSubmit();
          key('keyup');
        });
      }
      if (!(await changed())) { out.done++; throw fail('NO_CHANGE', `pressing Enter in "${a.target}" changed nothing on the page` + again(real)); }
    },
    async wait(a) {
      if (a.text) await visible(page.getByText(a.text)).first().waitFor({ timeout: a.seconds * 1000 })
        .catch(() => { throw fail('NOT_FOUND', `"${a.text}" did not appear`); });
      else await page.waitForTimeout(a.seconds * 1000);
    },
  };

  for (const a of input.actions) {
    try {
      await hook();
      await acts[a.action](a);
      out.done++;
    } catch (e) {
      out.code = e.code && /^[A-Z_]+$/.test(e.code) ? e.code : 'FAILED';
      out.error = String(e.message).split('\n')[0].slice(0, 300);
    }
    if (await unhook() && !out.error) {
      out.code = 'PAGE_ASKED';
      out.error = 'the page asked a question, listed in dialogs, and it was answered with Cancel. Ask the user before going on';
    }
    if (out.error) break;
  }
  try {
    if (input.actions.length && out.code !== 'HIDDEN') await settle();
    out.page = await read();
  } finally {
    for (const [name, fn] of listeners) page.off(name, fn);
  }
  return out;
}
