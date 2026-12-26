// The page shows only what the server sends. All text is inserted as text,
// never as HTML, because agent output is untrusted.
const $ = (id) => document.getElementById(id);
const csrf = document.querySelector('meta[name="csrf-token"]').content;
const banners = {
  fake: 'FAKE: scripted replies, no model is called',
  real: 'REAL: uses your subscription',
};
const labels = {
  prompt: 'You', message: 'Agent', tool: 'Tool', question: 'Question', approval: 'Permission', resolved: 'Answered',
  denied: 'Refused by policy', outcome: 'Accepted result', recovered: 'Recovery', audit: 'Tool request',
  gate: 'Test gate', command: 'Probe', diagnostic: 'Diagnostics', billing: 'Subscription check', other: 'Update',
};
const cards = new Map();

function report(message) {
  $('problem').textContent = message;
  $('problem').hidden = !message;
}

async function send(path, body = {}) {
  report('');
  try {
    const res = await fetch('/api/v1' + path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
      body: JSON.stringify(body),
    });
    const out = await res.json();
    if (!res.ok) throw new Error(out.error.message);
    return out;
  } catch (err) {
    report(err.message);
    return null;
  }
}

// busy disables a button until its command has finished.
async function busy(button, work) {
  button.disabled = true;
  try { return await work(); } finally { button.disabled = false; }
}

function element(tag, text, props = {}) {
  return Object.assign(document.createElement(tag), { textContent: text }, props);
}

async function loadRunners() {
  const res = await fetch('/api/v1/runners');
  if (!res.ok) { report('Could not check the runners.'); return; }
  const chosen = selectedRunner()?.value;
  const { runners } = await res.json();
  const rows = runners.map((r) => {
    const row = element('div', '');
    const label = element('label', '');
    const radio = element('input', '', { type: 'radio', name: 'runner', value: r.name, disabled: Boolean(r.blocked) });
    radio.dataset.kind = r.kind;
    radio.checked = !r.blocked && (chosen ? chosen === r.name : r.kind === 'fake');
    const status = r.blocked ? `blocked, ${r.blocked}` : r.state + (r.label ? `, ${r.label}` : '');
    label.append(radio, ` ${r.name} (${r.kind.toUpperCase()}): ${status}`);
    row.append(label);
    if (!r.blocked) {
      const signedIn = r.state === 'authenticated';
      const button = element('button', signedIn ? `Sign out of ${r.name}` : `Sign in to ${r.name}`, { type: 'button' });
      button.onclick = () => busy(button, async () => {
        if (await send(signedIn ? '/signout' : '/signin', { runner: r.name })) await loadRunners();
      });
      row.append(button);
    }
    if (r.capabilities) {
      const details = element('details', '');
      details.append(element('summary', `What ${r.name} offers`), element('p', capabilityText(r.capabilities)));
      row.append(details);
    }
    return row;
  });
  $('runners').replaceChildren(element('legend', 'Runner'), ...rows);
  showScenario();
}

const githubStates = {
  blocked: 'Not set up. Start the probe with -gh.', connected: 'Connected', signed_out: 'Signed out',
  expired: 'GitHub no longer accepts the sign-in. Sign in again.', unreachable: 'GitHub cannot be reached',
  insecure: 'Blocked: the token is not in the keychain', limited: 'Blocked: the sign-in has no access to repositories',
};

async function loadGitHub() {
  const res = await fetch('/api/v1/github');
  if (!res.ok) { $('github').textContent = 'Could not check GitHub.'; return; }
  const { state, login, signing_in: active, prompt, error } = await res.json();
  const text = [active ? 'Waiting for you to sign in' : githubStates[state] ?? 'Unknown', login, error].filter(Boolean).join(', ');
  if ($('github').textContent !== text) $('github').textContent = text; // so that it is announced once
  $('github-signin').hidden = active || !['signed_out', 'expired'].includes(state);
  $('github-cancel').hidden = !active;
  $('github-code').hidden = !prompt;
  if (prompt) {
    $('github-code').querySelector('strong').textContent = prompt.code;
    $('github-code').querySelector('a').href = prompt.url; // checked by the server
  }
  if (active) setTimeout(loadGitHub, 1000);
}

const selectedRunner = () => document.querySelector('input[name="runner"]:checked');
const showScenario = () => { $('scenario-row').hidden = selectedRunner()?.dataset.kind !== 'fake'; };

// capabilityText lists what a runner offers, with every gap and unknown named.
function capabilityText(c) {
  const by = (support) => Object.keys(c.features).filter((f) => c.features[f] === support).sort().join(', ') || 'none';
  const parts = [`${c.agent}, ACP version ${c.protocol}`, `Supported: ${by('supported')}`, `Unsupported: ${by('unsupported')}`,
    `The agent does not say: ${by('unknown')}`];
  if (c.unrecognised) parts.push(`Not known to nyxsmith: ${c.unrecognised.join(', ')}`);
  return parts.join('. ');
}

function card(e) {
  if (cards.has(e.run_id)) return cards.get(e.run_id);
  const node = $('run-card').content.firstElementChild.cloneNode(true);
  const { runner, source, role, unit } = e.payload;
  const find = (selector) => node.querySelector(selector);
  const path = `/runs/${e.run_id}`;
  node.classList.add(source);
  find('.banner').textContent = banners[source];
  find('h3').textContent = `${e.run_id}, ${runner}${role ? `, ${role} on ${unit}` : ''}`;
  const sources = source === 'fake' ? ['SIMULATED', 'CONTROLLED_FAULT'] : ['REAL', 'CONTROLLED_FAULT'];
  find('[name="source"]').append(...sources.map((s) => element('option', s)));
  find('.cancel').onclick = (ev) => busy(ev.target, () => send(`${path}/cancel`));
  find('.end').onclick = (ev) => busy(ev.target, () => send(`${path}/close`));
  find('.gate').onclick = (ev) => busy(ev.target, () => send(`${path}/gate`));
  const next = find('.next');
  next.onsubmit = (ev) => {
    ev.preventDefault();
    const input = next.querySelector('input');
    busy(next.querySelector('button'), async () => {
      if (await send(`${path}/${next.dataset.command}`, { prompt: input.value })) input.value = '';
    });
  };
  const evidence = find('.evidence');
  evidence.onsubmit = (ev) => {
    ev.preventDefault();
    const body = Object.fromEntries(new FormData(evidence));
    body.assertions = body.assertions.split('\n').filter((line) => line.trim());
    busy(evidence.querySelector('button'), () => send(`${path}/evidence`, body));
  };
  const entry = { node, find, path, lastType: '' };
  cards.set(e.run_id, entry);
  $('runs').prepend(node);
  $('empty').hidden = true;
  return entry;
}

function showRequest(c, request) {
  const form = c.find('.request');
  form.hidden = !request;
  if (!request) { form.replaceChildren(); return; }
  const answer = (body) => (ev) => {
    ev.preventDefault();
    busy(ev.submitter ?? ev.target, () => send(`${c.path}/answer`, { request_id: request.id, ...body() }));
  };
  const parts = [element('p', request.text)];
  for (const f of request.fields ?? []) {
    const label = element('label', f.title || f.name);
    const input = element(f.choices ? 'select' : 'input', '', { name: f.name, required: f.required });
    if (f.choices) input.append(element('option', 'Choose', { value: '' }), ...f.choices.map((v) => element('option', v)));
    label.append(input);
    parts.push(label);
  }
  if (request.options) {
    for (const o of request.options) {
      const button = element('button', o.name, { type: 'button' });
      button.onclick = answer(() => ({ action: 'accept', option: o.id }));
      parts.push(button);
    }
  } else {
    parts.push(element('button', 'Send answer'));
    form.onsubmit = answer(() => ({
      action: 'accept',
      content: Object.fromEntries([...new FormData(form)].filter(([, value]) => value !== '')),
    }));
    const decline = element('button', 'Decline', { type: 'button' });
    decline.onclick = answer(() => ({ action: 'decline' }));
    parts.push(decline);
  }
  form.replaceChildren(...parts);
}

function showRun(e) {
  const c = card(e);
  const { run } = e.payload;
  const details = [`State: ${run.state}`, `turns: ${run.turns}`];
  if (run.stop_reason) details.push(`result: ${run.stop_reason}`);
  if (run.cancelled) details.push(`cancel: ${run.cancelled}`);
  if (run.result) details.push(`accepted: ${run.result.id} from ${run.result.tool}`);
  if (run.error) details.push(`problem: ${run.error}`);
  if (run.reason) details.push(`cause: ${run.reason}`);
  if (run.reason === 'limit') details.push(`resets: ${run.resets_at || 'unknown'}`);
  c.find('.state').textContent = details.join('; ');
  c.find('.cancel').disabled = !['running', 'waiting'].includes(run.state);
  c.find('.end').disabled = run.state !== 'ready';
  const next = c.find('.next');
  next.hidden = !(run.state === 'ready' || run.can_resume);
  next.dataset.command = run.state === 'ready' ? 'prompt' : 'resume';
  next.querySelector('button').textContent = run.state === 'ready' ? 'Send' : 'Resume run';
  showRequest(c, run.request);
}

function showEvent(e) {
  if (e.kind === 'resync') {
    cards.clear();
    $('runs').replaceChildren();
    $('commands').replaceChildren(element('li', 'Older events are no longer available.'));
    return;
  }
  if (e.kind === 'run') { showRun(e); return; }
  if (!e.run_id) { $('commands').prepend(element('li', e.payload.text)); return; }
  const c = card(e);
  const log = c.find('.log');
  if (e.kind === 'message' && c.lastType === 'message') {
    log.lastElementChild.append(e.payload.text); // the next part of the same message
  } else {
    log.append(element('p', `${labels[e.kind] ?? e.kind}: ${e.payload.text ?? ''}`));
  }
  c.lastType = e.kind;
  log.scrollTop = log.scrollHeight;
}

$('runners').onchange = showScenario;
$('scenario').onchange = () => { $('prompt').value = `fake:${$('scenario').value}`; };
$('start').onsubmit = (ev) => {
  ev.preventDefault();
  const runner = selectedRunner();
  if (!runner) { report('Choose a runner.'); return; }
  busy($('run'), () => send('/runs', {
    runner: runner.value, role: $('role').value, unit: $('unit').value, prompt: $('prompt').value,
  }));
};
for (const command of ['signin', 'cancel']) {
  $(`github-${command}`).onclick = (ev) => busy(ev.target, async () => {
    await send(`/github/${command}`);
    await loadGitHub();
  });
}
$('verify').onclick = (ev) => busy(ev.target, () => send('/commands', { type: 'verify_canaries' }));

const stream = new EventSource('/api/v1/events');
stream.onopen = () => { $('stream').textContent = 'Live'; };
stream.onerror = () => {
  $('stream').textContent = stream.readyState === EventSource.CLOSED
    ? 'Disconnected. Open the link in the terminal again.' : 'Reconnecting';
};
stream.onmessage = (ev) => showEvent(JSON.parse(ev.data));
loadRunners();
loadGitHub();
