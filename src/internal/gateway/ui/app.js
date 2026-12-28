'use strict'
const $ = id => document.getElementById(id)
const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text !== undefined && text !== '') e.textContent = text; return e }
const btn = (text, on, cls) => { const b = el('button', cls, text); b.type = 'button'; b.onclick = on; return b }
const go = n => (n / 1e9).toLocaleString('fr-FR', {maximumFractionDigits: n < 1e10 ? 1 : 0}) + ' Go'
const num = n => n.toLocaleString('fr-FR', n >= 100 ? {maximumFractionDigits: 0} : {maximumSignificantDigits: 2})
const span = s => s < 90 ? Math.max(0, Math.round(s)) + ' s' : s < 5400 ? Math.round(s / 60) + ' min' : (s / 3600).toLocaleString('fr-FR', {maximumFractionDigits: 1}) + ' h'
const modes = {gpu: 'tout sur la carte graphique', hybrid: 'carte graphique et RAM', ram: 'en RAM', stream: 'mémoire et SSD', mmap: 'relu depuis le SSD', none: 'non utilisable'}
const working = ['queued', 'loading', 'searching', 'condensing', 'synthesizing', 'reading', 'thinking', 'writing', 'running']
const waiting = s => s === 'waiting'

let state = {models: [], ollama: []}, live = {running: {}, downloads: []}, chats = []
let cur = '', view = 'chat', chat = null, source = null
let served = '' // version du programme : après une mise à jour, la page doit suivre
let picked = localStorage.model || '', wanted = picked // choisi par la personne ; picked en diffère tant que ce modèle manque dans la liste

async function api(path, body, method) {
  const opt = method ? {method} : body === undefined ? {} : {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body)}
  const r = await fetch(path, opt).catch(e => { throw e instanceof TypeError ? new Error('Hub-IA ne répond pas : il est fermé ou redémarre.') : e })
  const j = await r.json().catch(() => ({}))
  if (!r.ok) throw new Error(j.error?.message || j.error || 'Erreur ' + r.status)
  return j
}

// Hub-IA fermé, par son icône ou par la page : le dire, et se reconnecter seul quand il revient.
const mute = 'Hub-IA ne répond plus, nouvelle tentative'
let lost = 0
function gone() {
  $('reopen').textContent = (state.journal ? 'Rouvrez-le depuis le menu Démarrer de Windows' : 'Relancez-le') + ' : cette page se reconnectera toute seule.'
  $('closed').hidden = false
}

// Flux du serveur : aucune demande en boucle.

function listen() {
  source?.close()
  const s = source = new EventSource('/vs/events' + (cur ? '?chat=' + encodeURIComponent(cur) : ''))
  const on = (k, f) => s.addEventListener(k, e => { if (s === source) f(JSON.parse(e.data)) })
  on('state', d => { state = d; drawModels(); drawPick(); drawPC(); drawVoices(); drawOnline(); drawUpdate(); if (served && served !== d.version) location.reload(); served = d.version })
  on('live', d => { live = d; drawRun(); drawCards(); drawDownloads(); drawStatus(); drawSearch(); drawUpdate(); drawJobs() })
  on('chats', d => { chats = d; drawChats() })
  on('chat', d => { chat = d; drawChat() })
  on('delta', addDelta)
  on('gone', () => open(''))
  s.onopen = () => { if (s === source) { clearTimeout(lost); lost = 0; $('closed').hidden = true; if ($('run').textContent === mute) drawRun() } }
  s.onerror = () => {
    if (s !== source) return
    $('run').textContent = mute
    lost ||= setTimeout(gone, live.update?.status === 'ready' ? 60000 : 4000) // une mise à jour redémarre Hub-IA toute seule
    if (s.readyState === 2) setTimeout(() => { if (s === source) listen() }, 3000)
  }
}

function show(v) {
  view = v
  for (const x of ['chat', 'models', 'pc', 'agent', 'savoir']) $('v-' + x).hidden = x !== v
  $('title').textContent = v === 'models' ? 'Modèles' : v === 'pc' ? 'Mon PC' : v === 'agent' ? 'Agent' : v === 'savoir' ? 'Savoir' : chat?.title || ''
  document.body.classList.remove('menu')
  drawChats()
}

function open(id) {
  if (id !== cur) hush()
  cur = id; chat = null; note('')
  history.replaceState(null, '', id ? '#' + id : location.pathname)
  show('chat'); drawChat(); listen()
  if (innerWidth > 760) $('t').focus()
}

// Liste des conversations

let editing = '', archives = false
function drawChats() {
  // Seule la saisie d'un titre bloque le dessin : un simple clic donne aussi le focus à son bouton.
  if (editing && document.activeElement?.matches('#chats input')) return
  const box = $('chats'), top = box.scrollTop
  box.textContent = ''
  const day = new Date().setHours(0, 0, 0, 0), main = chats.filter(c => !c.archived), old = chats.filter(c => c.archived)
  let group = ''
  for (const c of [...main.filter(c => c.favorite), ...main.filter(c => !c.favorite)]) {
    const t = +new Date(c.updated), g = c.favorite ? 'Favoris' : t >= day ? "Aujourd'hui" : t >= day - 864e5 ? 'Hier' : t >= day - 6048e5 ? 'Cette semaine' : 'Plus ancien'
    if (g !== group) box.append(el('h3', '', group = g))
    box.append(chatRow(c))
  }
  if (old.length) {
    const b = btn(`Archives (${old.length})`, () => { archives = !archives; drawChats(); $('chats').querySelector('.arch').focus() }, 'arch')
    b.setAttribute('aria-expanded', archives)
    box.append(b)
    if (archives) box.append(...old.map(chatRow))
  }
  box.scrollTop = top
}

function chatRow(c) {
  if (editing === c.id) return editor(c)
  const on = c.id === cur && view === 'chat', row = el('div', 'c' + (on ? ' on' : ''))
  const b = btn(c.title, () => { editing = ''; open(c.id) })
  if (on) b.setAttribute('aria-current', 'page')
  row.append(b)
  if (working.includes(c.status)) { const d = el('span', 'dot'); d.title = 'Réponse en cours'; row.append(d) }
  if (!c.archived) {
    const star = btn(c.favorite ? '★' : '☆', async () => { try { await api(`/vs/chats/${c.id}/favorite`, {favorite: !c.favorite}) } catch (e) { note(e.message) } }, 'more star' + (c.favorite ? ' on' : ''))
    star.title = c.favorite ? 'Retirer des favoris' : 'Ajouter aux favoris'
    star.setAttribute('aria-label', star.title + ' : ' + c.title); star.setAttribute('aria-pressed', !!c.favorite)
    row.append(star)
  }
  const more = btn('…', () => chatMenu(c, more), 'more')
  more.dataset.menu = c.id
  more.title = 'Renommer, archiver, supprimer'
  more.setAttribute('aria-label', 'Actions : ' + c.title); more.setAttribute('aria-haspopup', 'menu'); more.setAttribute('aria-expanded', menu?.id === c.id)
  row.append(more)
  return row
}

// Menu « … ». Posé sur la page et non dans la liste : elle défile, coupe ce qui dépasse et se redessine.

let menu = null // {id, box}
const menuButton = id => $('chats').querySelector(`[data-menu="${CSS.escape(id)}"]`)
function closeMenu(focus) {
  if (!menu) return
  const b = menuButton(menu.id)
  menu.box.remove(); menu = null
  b?.setAttribute('aria-expanded', false)
  if (focus) b?.focus()
}

function chatMenu(c, from) {
  const again = menu?.id === c.id
  closeMenu()
  if (again) return
  const box = el('div'), away = state.here === false
  box.id = 'cmenu'; box.setAttribute('role', 'menu'); box.setAttribute('aria-label', 'Actions : ' + c.title)
  const item = (text, on, cls) => { const b = btn(text, on, cls); b.setAttribute('role', 'menuitem'); box.append(b); return b }
  item('Renommer', () => { closeMenu(); editing = c.id; drawChats(); $('chats').querySelector('input')?.select() })
  item(c.archived ? 'Désarchiver' : 'Archiver', async () => {
    try { await api(`/vs/chats/${c.id}/archive`, {archived: !c.archived}) } catch (e) { box.querySelector('.err')?.remove(); box.append(el('p', 'err small', e.message)); return }
    chats = chats.map(x => x.id === c.id ? {...x, archived: !c.archived} : x)
    closeMenu()
    if (!c.archived && c.id === cur && view === 'chat') open(''); else drawChats()
  })
  const del = item('Supprimer', () => { closeMenu(); askDelete(c) }, 'err')
  if (away) { del.disabled = true; box.append(el('p', 'mut small', 'Suppression possible seulement depuis le PC où tourne Hub-IA.')) }
  document.body.append(box)
  menu = {id: c.id, box}
  from.setAttribute('aria-expanded', true)
  const r = from.getBoundingClientRect(), h = box.offsetHeight
  box.style.left = Math.max(8, Math.min(r.left, innerWidth - box.offsetWidth - 8)) + 'px'
  box.style.top = Math.max(8, r.bottom + 4 + h > innerHeight ? r.top - h - 4 : r.bottom + 4) + 'px'
  box.onkeydown = e => {
    const l = [...box.querySelectorAll('button:enabled')], i = l.indexOf(document.activeElement)
    const to = {ArrowDown: i + 1, ArrowUp: i - 1 + l.length, Home: 0, End: l.length - 1}[e.key]
    if (to !== undefined) { e.preventDefault(); l[to % l.length].focus() }
    if (e.key === 'Escape') { e.stopPropagation(); closeMenu(true) }
    if (e.key === 'Tab') closeMenu(true)
  }
  box.querySelector('button').focus()
}
document.addEventListener('pointerdown', e => { if (menu && !menu.box.contains(e.target) && !e.target.closest('[data-menu]')) closeMenu() })
$('chats').addEventListener('scroll', () => closeMenu(), {passive: true})
addEventListener('resize', () => closeMenu())

function askDelete(c) {
  const d = el('dialog'), err = el('p', 'err'), no = btn('Annuler', () => d.close()), acts = el('div', 'act')
  const yes = btn('Supprimer', async () => {
    yes.disabled = true
    try { await api(`/vs/chats/${c.id}/delete`, {}) } catch (e) { err.textContent = e.message; yes.disabled = false; return }
    d.close()
    chats = chats.filter(x => x.id !== c.id)
    if (c.id === cur) open(''); else drawChats()
  }, 'danger')
  const h = el('h2', '', 'Supprimer cette conversation ?')
  h.id = 'del-title'; d.setAttribute('aria-labelledby', h.id)
  acts.append(no, yes)
  d.append(h, el('p', '', `« ${c.title} » et ses photos seront effacées de ce PC, sans retour possible.`), el('p', 'mut small', 'Les fiches gardées dans « Savoir » restent.'), err, acts)
  d.onclose = () => { d.remove(); menuButton(c.id)?.focus() }
  document.body.append(d)
  d.showModal(); no.focus()
}

function editor(c) {
  const row = el('div', 'c act'), i = el('input'), end = () => { editing = ''; document.activeElement?.blur(); drawChats() }
  i.value = c.title; i.setAttribute('aria-label', 'Titre')
  const save = async () => { try { await api(`/vs/chats/${c.id}/rename`, {title: i.value}); c.title = i.value } catch {} end() }
  i.onkeydown = e => { if (e.key === 'Enter') save(); if (e.key === 'Escape') end() }
  row.append(i, btn('Renommer', save), btn('Annuler', end))
  return row
}

// Conversation

let last = null, views = [], raf = 0, stick = true
const log = $('log')
log.addEventListener('scroll', () => { stick = log.scrollHeight - log.scrollTop - log.clientHeight < 60; $('down').hidden = stick }, {passive: true})
$('down').onclick = () => { log.scrollTop = log.scrollHeight }

function drawChat() {
  if (view === 'chat') $('title').textContent = chat?.title || ''
  log.textContent = ''; last = null; views = []; $('send').disabled = false
  if (!chat) {
    if (cur) return
    const e = el('div', 'empty')
    const some = state.models.some(m => m.decision.engine) || state.ollama.length
    e.append(el('h1', '', some ? 'Que voulez-vous savoir ?' : 'Commençons par un modèle'))
    if (!some) e.append(el('p', 'mut', "Hub-IA peut chercher ceux qui conviennent à votre PC."), btn('Trouver un modèle', () => { show('models'); suggest() }, 'p'))
    log.append(e)
    return
  }
  const asked = chat.messages.findLast(m => m.role === 'user')
  if (asked) $('length').value = lengths(asked.length)
  chat.messages.forEach((m, i) => log.append(m.role === 'user' ? question(m) : answer(m, i, i === chat.messages.length - 1)))
  log.scrollTop = log.scrollHeight; stick = true; $('down').hidden = true
  drawStatus()
}

function question(m) {
  const d = el('div', 'u')
  for (const n of m.images || []) { const i = el('img'); i.src = '/vs/images/' + encodeURIComponent(n); i.alt = 'Photo jointe'; i.onload = () => { if (stick) log.scrollTop = log.scrollHeight }; d.append(i) }
  for (const f of m.files || []) d.append(el('div', 'chip', f.name))
  if (m.content) d.append(el('div', 'txt', m.content))
  return d
}

function answer(m, i, isLast) {
  const d = el('div', 'a'), who = el('div', 'who'), think = el('details'), tx = el('div'), steps = el('div', 'steps'), body = el('div'), src = el('div', 'src'), st = el('div', 'st')
  think.append(el('summary', '', 'Réflexion'), tx); think.hidden = !m.thinking; tx.textContent = m.thinking || ''
  d.append(who, think, steps, body, src, st)
  const v = {m, who, think, tx, steps, body, src, st, blocks: [], i, isLast}
  views.push(v)
  render(v)
  if (isLast) last = v; else foot(v)
  return d
}

function addDelta(d) {
  if (!last) return
  const m = last.m
  const content = (m.content || '') + (d.content || ''), thinking = (m.thinking || '') + (d.thinking || '')
  if (d.thinking) { last.think.hidden = false; last.tx.append(d.thinking) }
  const was = working.includes(m.status)
  last.m = chat.messages[chat.messages.length - 1] = {...d, content, thinking, sources: d.sources || m.sources}
  if (!raf) raf = requestAnimationFrame(() => { // un seul dessin par image, même à 100 tokens par seconde
    raf = 0
    if (!last) return
    render(last); drawStatus()
    if (stick) log.scrollTop = log.scrollHeight
  })
  if (was && !working.includes(d.status) && document.hidden) document.title = 'Réponse prête : ' + (chat.title || 'Hub-IA')
}
document.addEventListener('visibilitychange', () => { if (!document.hidden) document.title = 'Hub-IA' })

function drawStatus() { if (last) foot(last) }

// who écrit au-dessus de chaque réponse le modèle qui l'a vraiment faite, tel que le serveur l'a constaté.
function who(v) {
  const m = v.m, before = chat?.messages.slice(0, v.i).findLast(x => x.role === 'assistant' && x.model)?.model
  const name = working.includes(m.status) && !m.engine ? m.model + ', pas encore chargé' : (m.before ? m.before + ', puis ' : '') + (m.model || '')
  const t = before && m.model && before !== m.model ? `Changement de modèle : ${name}` : name
  if (v.who.textContent !== t) v.who.textContent = t
}

function foot(v) {
  const m = v.m, st = v.st, r = live.running || {}, now = Date.now() / 1000, since = +new Date(m.start) / 1000
  const out = []
  who(v)
  const act = (t, f) => out.push(btn(t, f))
  const run = a => api(`/vs/chats/${cur}/${a}`, {model: a === 'stop' ? '' : picked}).catch(e => note(e.message))
  if (working.includes(m.status)) {
    let t = {queued: 'En attente (file)' + (r.model && r.model !== m.model ? ' : ' + r.model + ' finit son travail' : ''),
      loading: 'Chargement du modèle', searching: 'Recherche sur Internet : « ' + m.query + ' »', condensing: 'Conversation longue : agrandissement de sa mémoire', synthesizing: 'Conversation longue : synthèse des anciens messages', reading: 'Lecture de la question' + (m.progress > 0 && m.progress < 1 ? ' ' + Math.round(m.progress * 100) + ' %' : ''), thinking: 'Réflexion (Thinking)', writing: 'Génération de la réponse', running: 'Commande en cours' + (m.query ? ' : ' + m.query : '')}[m.status]
    t += ', ' + span(now - since)
    if (m.speed && m.status === 'writing') t += `, ${num(m.speed)} tok/s`
    out.push(el('span', 'dot'), el('span', '', t), btn('Arrêter', () => run('stop')))
    if (m.status === 'loading' && r.last) out.push(el('span', 'small', r.last.slice(0, 110)))
    if (m.slow) out.push(el('span', 'err small', 'Ce modèle sera lent : ' + m.slow + '.'))
    if (r.quiet) out.push(el('span', 'err', `Le moteur n'a plus aucune activité depuis ${span(r.quiet)} : il est sans doute bloqué. Vous pouvez arrêter et relancer.`))
  } else {
    if (m.error) out.push(el('div', 'err', m.error))
    const tail = {stopped: 'Arrêté', interrupted: 'Hub-IA a été fermé pendant la réponse', full: 'Mémoire de conversation pleine', waiting: 'En attente de votre accord'}[m.status]
    if (tail) out.push(el('span', '', tail))
    const facts = [m.tokens && `${m.tokens} tokens`, m.speed && `${num(m.speed)} tok/s`, m.end && m.start && span((new Date(m.end) - new Date(m.start)) / 1000)].filter(Boolean)
    if (facts.length) out.push(el('span', '', facts.join(', ')))
    if (m.content) act(reading?.i === v.i && reading.chat === cur ? 'Arrêter la lecture' : 'Écouter', () => reading?.i === v.i ? hush() : read(v.i))
    if (m.content) act('Copier', async e => { await navigator.clipboard.writeText(m.content); e.target.textContent = 'Copié' })
    if (v.isLast) {
      if (['stopped', 'interrupted', 'full', 'error'].includes(m.status) && m.content) act('Poursuivre', () => run('resume'))
      act('Refaire', () => run('retry'))
      if (m.parts) act('Tout lire', () => run('full'))
    }
  }
  if (m.looped) out.push(el('span', 'small', 'Arrêtée : le modèle se répétait en boucle.'))
  if (m.parts) out.push(el('span', 'small', `Fichier long : ${m.file_read ? m.file_read + ' % lus, choisis selon la question' : 'seuls les passages utiles à la question ont été lus'}. « Tout lire » lit le reste.`))
  if (m.older) out.push(el('span', 'small', `Conversation longue : derniers messages relus en entier. Des ${m.older} plus anciens, ${!m.synth ? '' : m.synth < 100 ? `une synthèse lue à ${m.synth} %, et ` : 'une synthèse, et '}${m.older_read || 0} % relus mot pour mot, choisis selon la question. Rien n'est effacé : pour un détail oublié, reprenez un mot du passage.`))
  if (m.strays && v.isLast && !working.includes(m.status)) act('Nouveau sujet ? Nouvelle conversation', () => { const q = chat.messages.findLast(x => x.role === 'user'); open(''); $('t').value = q.content; grow(); $('t').focus() })
  const key = out.map(x => x.className + x.textContent).join('|')
  if (st.dataset.k !== key) { st.dataset.k = key; st.replaceChildren(...out) }
  if (last === v && !sending) $('send').disabled = working.includes(m.status)
}
setInterval(() => { if (last && working.includes(last.m.status)) { drawStatus(); if (talking && !talking.mic && $('said').textContent !== speaking) said(doing[last.m.status] || 'Je réfléchis', true) } }, 1000)

// Markdown réduit, construit nœud par nœud : le texte du modèle n'est jamais du HTML.
// Seuls les blocs qui changent sont refaits, donc une réponse de 50 pages reste fluide.

function split(text) {
  const out = []
  let buf = [], fence = ''
  const push = () => { if (buf.length) out.push(buf.join('\n')); buf = [] }
  for (const line of text.split('\n')) {
    const f = line.match(/^\s*(```+|~~~+)/)
    if (fence) { buf.push(line); if (f && line.trim().startsWith(fence) && !line.trim().slice(fence.length).trim()) { fence = ''; push() } }
    else if (f) { push(); fence = f[1]; buf.push(line) }
    else if (!line.trim()) push()
    else if (/^#{1,6}\s/.test(line)) { push(); buf.push(line); push() }
    else buf.push(line)
  }
  push()
  return out
}

function render(v) {
  const next = split(v.m.content || ''), box = v.body
  cites = v.m.sources || []
  next.forEach((t, i) => {
    if (v.blocks[i] === t) return
    const n = block(t), old = box.children[i]
    if (old) old.replaceWith(n); else box.append(n)
  })
  while (box.children.length > next.length) box.lastChild.remove()
  v.blocks = next
  drawSteps(v)
  drawSources(v)
}

function drawSteps(v) {
  const l = v.m.steps || [], k = JSON.stringify(l) + v.m.status
  if (v.steps.dataset.k === k) return
  v.steps.dataset.k = k; v.steps.replaceChildren()
  for (const s of l) {
    const d = el('details', 'step'), sum = el('summary')
    const mark = s.pending ? '⏳ ' : s.error ? '✗ ' : '✓ '
    sum.append(el('span', 'tool', mark + s.title))
    d.append(sum)
    if (s.error) d.append(el('div', 'err small', s.error))
    for (const w of s.warnings || []) d.append(el('div', 'err small', '⚠ ' + w))
    if (s.output) { const pre = el('pre'); pre.append(el('code', '', s.output)); d.append(pre) }
    v.steps.append(d)
  }
  if (v.isLast && v.m.status === 'waiting') {
    const a = el('div', 'st')
    a.append(el('span', '', 'L\'agent attend votre accord.'),
      btn('Autoriser', () => api(`/vs/chats/${cur}/approve`, {}).catch(e => note(e.message)), 'p'),
      btn('Refuser', () => api(`/vs/chats/${cur}/refuse`, {}).catch(e => note(e.message))))
    v.steps.append(a)
  }
}

let cites = [] // sources de la réponse en cours de dessin : « [2] » y renvoie

const outside = (a, url, title) => { if (/^https?:\/\//.test(url)) a.href = url; a.target = '_blank'; a.rel = 'noreferrer noopener'; if (title) a.title = title; return a }

function drawSources(v) {
  const m = v.m, l = m.sources || [], k = l.length + (m.query || '') + (m.web_error || '')
  if (v.src.dataset.k === k) return
  v.src.dataset.k = k; v.src.replaceChildren(); v.src.hidden = !l.length && !m.web_error
  if (m.web_error) v.src.append(el('span', 'mut', `Recherche sur Internet sans résultat (${m.web_error}). Réponse faite avec ce que le modèle sait déjà.`))
  if (!l.length) return
  const d = el('details'), o = el('ol')
  d.append(el('summary', '', `Internet : ${l.length} page${l.length > 1 ? 's' : ''} pour « ${m.query} »`), o); d.open = true
  for (const s of l) {
    const li = el('li'), host = s.url.split('/')[2]
    li.append(outside(el('a', '', s.title), s.url), el('span', 'mut', ` ${host}` + (s.date ? ', ' + s.date.split('-').reverse().join('/') : ''))); o.append(li)
  }
  v.src.append(d)
}

function inline(e, text) {
  const re = /(`+)([\s\S]+?)\1|\*\*([\s\S]+?)\*\*|\*([^\s*][^*\n]*?)\*|\[([^\]\n]+)\]\((https?:\/\/[^\s)]+)\)|\[(\d{1,2}(?:\s*,\s*\d{1,2})*)\]/g
  let at = 0, m
  while ((m = re.exec(text))) {
    e.append(text.slice(at, m.index)); at = re.lastIndex
    if (m[2] !== undefined) e.append(el('code', '', m[2]))
    else if (m[3] !== undefined) inline(e.appendChild(el('strong')), m[3])
    else if (m[4] !== undefined) inline(e.appendChild(el('em')), m[4])
    else if (m[7] !== undefined) {
      const ns = m[7].split(',').map(Number)
      if (ns.every(n => cites[n - 1])) for (const n of ns) e.append(outside(el('a', 'cite', `[${n}]`), cites[n - 1].url, cites[n - 1].title))
      else e.append(m[0])
    } else e.append(outside(el('a', '', m[5]), m[6]))
  }
  e.append(text.slice(at))
  return e
}

function block(t) {
  let m = t.match(/^\s*(```+|~~~+)([^\n]*)\n?([\s\S]*)$/)
  if (m) {
    const code = m[3].replace(new RegExp('\\n?\\s*' + m[1] + '\\s*$'), ''), p = el('pre')
    p.append(el('code', '', code), btn('Copier', async e => { await navigator.clipboard.writeText(code); e.target.textContent = 'Copié' }))
    return p
  }
  if ((m = t.match(/^(#{1,6})\s+(.*)$/))) return inline(el(m[1].length < 3 ? 'h3' : 'h4'), m[2])
  const lines = t.split('\n')
  if (lines.length > 1 && /^\s*\|?[\s:|-]+\|[\s:|-]*$/.test(lines[1]) && lines[0].includes('|')) {
    const tb = el('table'), cells = l => l.trim().replace(/^\||\|$/g, '').split('|')
    lines.forEach((l, i) => { if (i === 1) return; const tr = el('tr'); for (const c of cells(l)) tr.append(inline(el(i ? 'td' : 'th'), c.trim())); tb.append(tr) })
    return tb
  }
  const item = /^(\s*)([-*+]|\d+[.)])\s+(.*)$/
  if (item.test(lines[0])) {
    const list = (n, s) => { const l = el(/\d/.test(n) ? 'ol' : 'ul'); if (l.tagName === 'OL') l.start = parseInt(n); l.dataset.i = s; return l }
    const root = list(lines[0].match(item)[2], lines[0].match(item)[1].length)
    let at = root, li = null
    for (const l of lines) {
      const k = l.match(item)
      if (!k) { if (li) { li.append(' '); inline(li, l.trim()) } continue }
      const ind = k[1].length
      if (li && ind > +at.dataset.i + 1) { at = li.appendChild(list(k[2], ind)) }
      while (ind < +at.dataset.i && at !== root) at = at.parentElement.closest('ul,ol')
      li = at.appendChild(inline(el('li'), k[3]))
    }
    return root
  }
  if (lines.every(l => l.startsWith('>'))) return inline(el('blockquote'), lines.map(l => l.replace(/^>\s?/, '')).join('\n'))
  if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(t)) return el('hr')
  const p = el('p')
  lines.forEach((l, i) => { if (i) p.append(el('br')); inline(p, l) })
  return p
}

// Saisie, photos, sons

let att = []
function note(t) { $('note').textContent = t; $('note').hidden = !t }
const grow = () => { const t = $('t'); t.style.height = 'auto'; t.style.height = t.scrollHeight + 2 + 'px' }
$('t').oninput = grow
$('t').onkeydown = e => { if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); $('f').requestSubmit() } }

function drawAtt() {
  $('att').replaceChildren(...att.map(a => {
    const c = el('div', 'chip')
    if (a.url) { const i = el('img'); i.src = a.url; i.alt = a.name; c.append(i) } else c.append(el('span', '', a.name + (a.wait ? ', ' + a.wait : '')))
    const x = btn('×', () => { att = att.filter(o => o !== a); a.abort?.abort(); drawAtt() }); x.setAttribute('aria-label', 'Retirer ' + a.name)
    c.append(x); return c
  }))
}

let sending = false
$('f').onsubmit = e => { e.preventDefault(); unlock(); send() }

async function send() {
  const text = $('t').value.trim()
  if ($('send').disabled || att.some(a => a.wait) || !text && !att.length) return
  if (!picked) { note('Choisissez d\'abord un modèle.'); return }
  $('send').disabled = sending = true; note('')
  const i = (chat?.messages.length || 0) + 1 // la réponse suit la question
  try {
    const r = await api('/vs/send', {chat: cur, model: picked, text, reflect: $('reflect').value, length: $('length').value, voice: !!talking, online: $('online').checked, agent: $('acts').checked, images: att.filter(a => a.url).map(a => a.url), files: att.filter(a => a.text !== undefined).map(a => ({name: a.name, text: a.text}))})
    $('t').value = ''; att = []; drawAtt(); grow()
    hush()
    if (r.chat !== cur) open(r.chat)
    if (!talking && localStorage.auto) read(i)
    return i
  } catch (err) { note(err.message); $('send').disabled = false } finally { sending = false }
}

// Un ancien « Réfléchir » enfoncé vaut « Toujours réfléchir ».
$('reflect').value = localStorage.reflect || (localStorage.think === '1' ? 'always' : 'auto')
$('reflect').onchange = e => { localStorage.reflect = e.target.value }
const lengths = v => ['short', 'long'].includes(v) ? v : '' // « Normal » d'office, aussi pour les anciennes conversations
$('length').value = lengths(localStorage.length_)
$('length').onchange = e => { localStorage.length_ = e.target.value }

// Options : cochées au départ. Le modèle juge seul s'il doit chercher ou agir.
const drawOnline = () => { $('online').checked = localStorage.offline !== '1'; $('online-row').hidden = state.web_search === false }
$('online').onchange = e => { localStorage.offline = e.target.checked ? '' : '1' }
$('acts').checked = localStorage.noacts !== '1'
$('acts').onchange = e => { localStorage.noacts = e.target.checked ? '' : '1' }
drawOnline()
const options = on => { $('options').hidden = !on; $('opts').setAttribute('aria-expanded', on) }
$('opts').onclick = () => options($('options').hidden)
$('acts-set').onclick = () => { options(false); $('go-agent').click() }
document.addEventListener('pointerdown', e => { if (!$('options').contains(e.target) && e.target !== $('opts')) options(false) })
$('under').onkeydown = e => { if (e.key === 'Escape' && !$('options').hidden) { e.stopPropagation(); options(false); $('opts').focus() } }

$('add').onclick = () => $('file').click()
$('file').onchange = e => { take([...e.target.files].map(f => ({file: f, name: f.name}))); e.target.value = '' }
document.addEventListener('paste', e => { const f = [...e.clipboardData.files]; if (f.length) { e.preventDefault(); take(f.map(f => ({file: f, name: f.name}))) } })

async function photo(file) {
  const b = await createImageBitmap(file, {imageOrientation: 'from-image'})
  const k = Math.min(1, 4096 / Math.max(b.width, b.height)), c = el('canvas') // seulement pour les photos géantes : le modèle choisit lui-même ses détails
  c.width = Math.round(b.width * k); c.height = Math.round(b.height * k)
  const g = c.getContext('2d'); g.fillStyle = '#fff'; g.fillRect(0, 0, c.width, c.height); g.drawImage(b, 0, 0, c.width, c.height); b.close()
  return c.toDataURL('image/jpeg', .92)
}

const isModel = n => /\.(gguf|safetensors)$/i.test(n)
const isSound = f => /^(audio|video)\//.test(f.type) || /\.(mp3|wav|m4a|ogg|opus|flac|aac|webm|mp4)$/i.test(f.name)

async function take(list) {
  const models = list.filter(x => isModel(x.name)), dirs = new Set(models.filter(x => x.name.includes('/')).map(x => x.name.split('/')[0]))
  if (models.length) { show('models'); addModels(models, list.filter(x => dirs.has(x.name.split('/')[0]))) }
  for (const {file, name} of list) {
    if (isModel(name) || dirs.has(name.split('/')[0])) continue
    show('chat'); note('')
    const a = {name: file.name}
    try {
      if (file.type.startsWith('image/')) { a.wait = 'préparation'; att.push(a); drawAtt(); a.url = await photo(file); a.wait = '' }
      else if (isSound(file)) { await voice(file, a) }
      else {
        if (file.size > 4e6) throw new Error('fichier trop gros pour être lu en entier (4 Mo au plus)')
        const t = await file.text()
        if (t.includes('\0')) throw new Error('ce format n\'est pas du texte')
        a.text = t; att.push(a)
      }
    } catch (e) { att = att.filter(o => o !== a); note(`${file.name} : ${file.type.startsWith('image/') ? 'photo illisible par le navigateur' : e.message}`) }
    drawAtt()
  }
}

// Le navigateur sait lire tous les formats de son ; whisper reçoit toujours du WAV 16 kHz.
async function wav(blob, from = 0) {
  const ctx = new OfflineAudioContext(1, 1, 16000), a = await ctx.decodeAudioData(await blob.arrayBuffer())
  const skip = Math.min(a.length, Math.max(0, Math.round(from * 16000))), n = a.length - skip, out = new DataView(new ArrayBuffer(44 + n * 2)), chans = [...Array(a.numberOfChannels)].map((_, i) => a.getChannelData(i).subarray(skip))
  const s = (o, t) => [...t].forEach((c, i) => out.setUint8(o + i, c.charCodeAt()))
  s(0, 'RIFF'); out.setUint32(4, 36 + n * 2, true); s(8, 'WAVEfmt '); out.setUint32(16, 16, true); out.setUint16(20, 1, true); out.setUint16(22, 1, true)
  out.setUint32(24, 16000, true); out.setUint32(28, 32000, true); out.setUint16(32, 2, true); out.setUint16(34, 16, true); s(36, 'data'); out.setUint32(40, n * 2, true)
  for (let i = 0; i < n; i++) { let v = 0; for (const c of chans) v += c[i]; out.setInt16(44 + i * 2, Math.max(-1, Math.min(1, v / chans.length)) * 32767, true) }
  return new Blob([out], {type: 'audio/wav'})
}

async function transcribe(blob, signal, from, talk) {
  const f = new FormData(), w = await wav(blob, from), s = w.size / 32000
  f.append('file', w, 'son.wav'); f.append('response_format', 'json')
  // whisper calcule toujours 30 s de son ; un message court n'a pas besoin de tout.
  if (s < 14) f.append('audio_ctx', Math.max(768, Math.ceil(s * 50 / 64) * 64 + 384))
  // La langue du navigateur évite à whisper une passe pour la deviner ; un fichier peut être dans n'importe laquelle.
  if (from !== undefined) f.append('language', navigator.language.slice(0, 2))
  const t0 = performance.now(), fast = talk && localStorage.ear === 'fast'
  const r = await fetch('/v1/audio/transcriptions' + (fast ? '?fast=1' : ''), {method: 'POST', body: f, signal}), j = await r.json().catch(() => ({}))
  if (!r.ok) throw new Error(j.error?.message || j.error || 'transcription impossible')
  const took = performance.now() - t0
  if (talk && talk.turns++ && took > 5000 && s < 14) localStorage.ear = 'fast' // la première fois, le chargement compte aussi
  return (j.text || '').replace(/\s+/g, ' ').trim()
}

async function voice(blob, a, from) {
  if (!state.voice?.ready) { needVoice(); return }
  a.wait = 'transcription'; a.abort = new AbortController(); att.push(a); drawAtt()
  try {
    const t = $('t'), text = await transcribe(blob, a.abort.signal, from)
    if (!text) note('Aucune parole reconnue.')
    t.value = (t.value ? t.value.trimEnd() + ' ' : '') + text; grow(); t.focus()
  } catch (e) { if (e.name !== 'AbortError') throw e } finally { att = att.filter(o => o !== a); drawAtt() }
}

function needVoice() {
  const n = $('note'), v = state.voice || {}
  if (live.downloads.some(d => d.id === 'voix-whisper' && d.status === 'running')) { note('La reconnaissance vocale se télécharge, voyez la page Modèles.'); return }
  n.hidden = false; n.replaceChildren('La reconnaissance vocale n\'est pas encore installée. ')
  if (v.installable) n.append(btn('Installer (environ 800 Mo)', async e => {
    e.target.disabled = true
    try { await api('/vs/voice/install', {}); note('Téléchargement lancé. Le micro marchera dès qu\'il est fini.') } catch (x) { note(x.message) }
  }))
}

let rec = null
// Hors de ce PC, l'adresse est en http : les navigateurs y interdisent le micro.
const noMic = () => isSecureContext ? 'Le navigateur n\'a pas accès au micro. Autorisez-le pour cette page.' : 'Depuis un autre appareil, le navigateur interdit le micro à cette page. Il marche sur le PC où tourne Hub-IA.'
const micOn = on => { const b = $('mic'); b.classList.toggle('on', on); b.setAttribute('aria-label', on ? 'Terminer la dictée' : 'Dicter'); b.title = on ? 'Terminer : le texte s\'écrit dans le message' : 'Dicter : écrit ce que vous dites' }
$('mic').onclick = async () => {
  if (rec) { rec.stop(); return }
  if (!state.voice?.ready) { needVoice(); return }
  note(''); hush()
  let s
  try { s = await navigator.mediaDevices.getUserMedia({audio: true}) } catch { note(noMic()); return }
  const parts = []
  rec = new MediaRecorder(s)
  rec.ondataavailable = e => parts.push(e.data)
  rec.onstop = async () => {
    s.getTracks().forEach(t => t.stop()); const type = rec.mimeType; rec = null
    micOn(false)
    try { await voice(new Blob(parts, {type}), {name: 'Votre voix'}, 0) } catch (e) { note(e.message) }
  }
  rec.start(); micOn(true)
}

// Lecture à voix haute : la réponse est lue phrase par phrase, même pendant qu'elle s'écrit.

const sleep = ms => new Promise(r => setTimeout(r, ms))
let sound = null, reading = null
function unlock() { sound ??= new AudioContext(); if (sound.state !== 'running') sound.resume(); return sound } // à appeler pendant un clic
const feet = () => views.forEach(foot)

function hush() {
  const r = reading
  if (!r) return
  reading = null; r.abort.abort(); r.nodes.forEach(n => n.stop()); globalThis.speechSynthesis?.cancel(); feet()
}

// pieces ne rend, tant que le texte grandit, que les phrases terminées.
function pieces(text, done) {
  const out = []
  for (const b of split(text)) {
    if (/^\s*(```|~~~)/.test(b)) { out.push(''); continue }
    let buf = ''
    for (const s of b.split(/(?<=[.!?…][»")*\]]*)\s+(?=\S)|\n(?=\s*(?:[-*+]|\d+[.)])\s)/)) { buf += (buf && ' ') + s; if (buf.length > 40) { out.push(buf); buf = '' } }
    if (buf) out.push(buf)
  }
  if (!done) out.pop()
  return out
}

const count = (t, re) => (t.match(re) || []).length
const english = t => count(t, /\b(the|and|is|of|to|that|with|for|are|you|this|it)\b/gi) > count(t, /\b(le|la|les|des|et|est|une?|que|pour|dans|vous|du|en)\b/gi)
// Seules les voix installées sur le PC comptent : les autres envoient le texte sur Internet.
const local = lang => globalThis.speechSynthesis?.getVoices().find(v => v.localService && v.lang.toLowerCase().startsWith(lang))
const canSpeak = () => state.speech?.ready || local('fr') || local('en')

async function read(i, sample) {
  hush()
  if (!canSpeak()) { note('Lecture à voix haute : ' + (state.speech?.why || 'indisponible') + '.'); return }
  const ctx = unlock(), r = reading = {chat: cur, i, abort: new AbortController(), nodes: [], lines: [], until: 0}, mine = () => r === reading
  feet()
  let at = 0, k = 0
  try {
    while (mine()) {
      const m = sample ? {content: sample} : chat && cur === r.chat ? chat.messages[i] : null, busy = !m || working.includes(m.status)
      const p = m ? pieces(m.content || '', !busy) : []
      if (k >= p.length) { if (!busy) break; await sleep(120); continue }
      if (at - ctx.currentTime > 15) { await sleep(200); continue } // assez d'avance : le processeur sert d'abord à répondre
      const t = p[k++]
      if (!t) continue
      const lang = english(t) ? 'en' : 'fr', v = (lang === 'en' || !state.speech?.ready) && (local(lang) || !state.speech?.ready && local('fr'))
      if (v) {
        while (mine() && at > ctx.currentTime) await sleep(50)
        if (!mine()) return
        const u = new SpeechSynthesisUtterance(block(t).textContent.replace(/\s?\[\d{1,2}(, ?\d{1,2})*\]/g, '')); u.voice = v; u.lang = v.lang
        r.simulated = true; if (talking) { caption(u.text); said(speaking, true) } // le volume de cette voix ne se mesure pas
        await new Promise(ok => { u.onend = u.onerror = ok; speechSynthesis.speak(u) })
        r.simulated = false
        continue
      }
      const res = await fetch('/v1/audio/speech', {method: 'POST', headers: {'Content-Type': 'application/json'}, signal: r.abort.signal, body: JSON.stringify({input: t, voice: localStorage.voice || '', response_format: 'wav'})})
      if (res.status === 204) continue
      if (!res.ok) { const j = await res.json().catch(() => ({})); throw new Error(j.error?.message || j.error || 'lecture impossible') }
      const b = await ctx.decodeAudioData(await res.arrayBuffer())
      if (!mine()) return
      const n = ctx.createBufferSource(); n.buffer = b; n.connect(loud())
      at = Math.max(at + .12, ctx.currentTime + .03); n.start(at); r.lines.push({at, text: block(t).textContent}); r.until = at += b.duration
      r.nodes.push(n); n.onended = () => { r.nodes = r.nodes.filter(x => x !== n) }
    }
    while (mine() && at > ctx.currentTime) await sleep(50)
  } catch (e) { if (e.name !== 'AbortError') { note(e.message); if (talking) endTalk() } } finally { if (mine()) { reading = null; feet() } }
}

function drawVoices() {
  const s = state.speech || {}, names = s.voices || [], sel = $('voices'), want = names.includes(localStorage.voice) ? localStorage.voice : names[0]
  sel.replaceChildren(...names.map(n => { const o = el('option', '', n[0].toUpperCase() + n.slice(1)); o.value = n; return o }))
  if (want) sel.value = want
  sel.hidden = !names.length; $('try').hidden = !canSpeak(); $('auto').checked = !!localStorage.auto
  $('vwhy').textContent = s.ready ? 'Tout se passe sur ce PC, sans carte graphique ni Internet. Voix françaises de Kyutai (Pocket TTS, licence CC BY 4.0).'
    : `La voix de Hub-IA n'est pas disponible : ${s.why || 'non installée'}.` + (local('fr') ? ' La voix française de Windows la remplace.' : '')
}
$('voices').onchange = e => { localStorage.voice = e.target.value }
$('auto').onchange = e => { localStorage.auto = e.target.checked ? '1' : '' }
$('try').onclick = () => read(-1, 'Bonjour ! Je suis la voix de Hub-IA, et je parle sans connexion.')
globalThis.speechSynthesis?.addEventListener?.('voiceschanged', drawVoices)

// Conversation à voix haute : écouter, transcrire, envoyer, lire la réponse, recommencer.

let talking = null
const said = (t, cut) => { if ($('said').textContent !== t) $('said').textContent = t; if ($('cut').hidden === !!cut) $('cut').hidden = !cut }
const listening = 'Je vous écoute', speaking = 'Je réponds'
const doing = {loading: 'Je charge le modèle', searching: 'Je cherche sur Internet', running: 'J\'exécute la commande'}

function endTalk() {
  const k = talking
  if (!k) return
  talking = null; k.abort.abort(); k.stream?.getTracks().forEach(t => t.stop()); hush(); said(''); $('talk').setAttribute('aria-pressed', false); closeVoice()
}

$('talk').onclick = async () => {
  if (talking) { endTalk(); return }
  if (!state.voice?.ready) { needVoice(); return }
  if (!canSpeak()) { note('Lecture à voix haute : ' + (state.speech?.why || 'indisponible') + '.'); return }
  if (!picked) { note('Choisissez d\'abord un modèle.'); return }
  if (rec) return
  unlock(); hush(); note('')
  const k = talking = {abort: new AbortController(), turns: 0}
  $('talk').setAttribute('aria-pressed', true); openVoice(); said('J\'ouvre le micro')
  try {
    try { k.stream = await navigator.mediaDevices.getUserMedia({audio: {echoCancellation: true, noiseSuppression: true, autoGainControl: true}}) } catch { throw new Error(noMic()) }
    if (talking !== k) { k.stream.getTracks().forEach(t => t.stop()); return }
    while (talking === k) {
      if (last && working.includes(last.m.status)) { said('Une réponse est en cours', true); await sleep(200); continue }
      said(listening)
      const h = await hear(k)
      if (talking !== k) return
      if (!h) { note('Plus aucune parole depuis deux minutes : le micro est coupé.'); break }
      said('Je transcris')
      const text = await transcribe(h.blob, k.abort.signal, h.from, k)
      if (talking !== k) return
      if (!/[\p{L}\p{N}]/u.test(text.replace(/\[[^\]]*\]|\([^)]*\)|\*[^*]*\*/g, ''))) continue // « [Musique] », « (rires) » : whisper décrit un bruit
      $('heard').textContent = text; caption('')
      $('t').value = ($('t').value.trim() + ' ' + text).trim(); grow()
      const i = await send()
      if (i === undefined) break // la raison est déjà affichée
      said('Je réfléchis', true)
      const id = cur
      for (;;) {
        await read(i)
        if (cur !== id || talking !== k) return
        const m = chat?.messages[i]
        if (m?.status !== 'waiting') break
        const yes = await consent(k, m.steps.at(-1))
        if (talking !== k) return
        said('Je réfléchis', true)
        await api(`/vs/chats/${id}/${yes ? 'approve' : 'refuse'}`, {})
        while (talking === k && chat?.messages[i]?.status === 'waiting') await sleep(50)
      }
      if (chat?.messages[i]?.status === 'error') { note(chat.messages[i].error); break }
    }
  } catch (e) { if (e.name !== 'AbortError') note(e.message) } finally { if (talking === k) endTalk() }
}

const cut = () => { hush(); if (last && working.includes(last.m.status)) api(`/vs/chats/${cur}/stop`, {model: ''}).catch(e => note(e.message)) }
$('cut').onclick = cut
$('end').onclick = endTalk
addEventListener('keydown', e => { if (e.key === 'Escape' && talking && !editing) { if ($('cut').hidden) endTalk(); else cut() } })

// hear enregistre jusqu'à 1,2 s de silence après la parole ; le seuil suit le bruit de la pièce.
async function hear(k) {
  const src = sound.createMediaStreamSource(k.stream), an = sound.createAnalyser(), data = new Float32Array(an.fftSize = 2048)
  k.mic = an
  src.connect(an); k.stream.getTracks().forEach(t => { t.enabled = true })
  let floor = .01, heard = 0, quiet = 0, from = 0, parts, mr, began
  const start = () => { parts = []; const p = parts; mr = new MediaRecorder(k.stream); mr.ondataavailable = e => p.push(e.data); mr.start(); began = performance.now() }
  const finish = () => new Promise(ok => { mr.onstop = ok; mr.stop() })
  const t0 = performance.now()
  let prev = t0
  start()
  try {
    for (;;) {
      await sleep(40)
      if (talking !== k) { await finish(); return null }
      const now = performance.now(), dt = now - prev; prev = now
      an.getFloatTimeDomainData(data)
      const v = Math.sqrt(data.reduce((s, x) => s + x * x, 0) / data.length), loud = v > Math.max(.008, floor * 3)
      if (!loud) floor += (v - floor) * .05
      if (loud) { if (!heard) from = (now - began) / 1000 - .5; heard += dt; quiet = 0 } else quiet += dt
      if (heard < 200 && quiet > 600) heard = 0 // un choc, une porte
      if (heard && quiet > 1200) { await finish(); return {blob: new Blob(parts, {type: mr.mimeType}), from: Math.max(0, from)} }
      if (!heard && now - t0 > 12e4) { await finish(); return null }
      if (!heard && now - began > 2e4) { await finish(); start() }
    }
  } finally { src.disconnect(); k.mic = null; k.stream.getTracks().forEach(t => { t.enabled = false }) }
}

// Glisser-déposer : fichiers et dossiers

let depth = 0
addEventListener('dragenter', e => { if (e.dataTransfer?.types.includes('Files')) { e.preventDefault(); depth++; $('drop').hidden = false } })
addEventListener('dragover', e => { if (e.dataTransfer?.types.includes('Files')) e.preventDefault() })
addEventListener('dragleave', () => { if (--depth <= 0) { depth = 0; $('drop').hidden = true } })
addEventListener('drop', async e => {
  if (!e.dataTransfer?.files.length) return
  e.preventDefault(); depth = 0; $('drop').hidden = true
  const entries = [...e.dataTransfer.items].map(i => i.webkitGetAsEntry?.()).filter(Boolean), out = []
  const walk = async x => {
    if (out.length > 2000) return
    if (x.isFile) out.push({file: await new Promise((a, b) => x.file(a, b)), name: x.fullPath.slice(1)})
    else { const r = x.createReader(); for (;;) { const l = await new Promise((a, b) => r.readEntries(a, b)); if (!l.length) break; for (const c of l) await walk(c) } }
  }
  if (entries.length) for (const x of entries) await walk(x)
  else for (const f of e.dataTransfer.files) out.push({file: f, name: f.name})
  take(out)
})

async function addModels(models, group) {
  const msg = $('lmsg'), done = new Set()
  msg.className = ''
  for (const {file, name} of models) {
    const key = name.includes('/') ? name.split('/')[0] : name.replace(/-\d{5}-of-\d{5}\.gguf$/i, '')
    if (done.has(key)) continue
    done.add(key); msg.textContent = `Recherche de ${key} sur vos disques...`
    try {
      const r = await api('/vs/locate', {name, size: file.size})
      if (r.found) { await follow(r.path, `${key} est utilisé là où il est, sans copie : ${r.path}`); continue }
      const all = name.includes('/') ? group.filter(x => x.name.startsWith(key + '/')) : models.filter(x => x.name === name || x.name.startsWith(key + '-0'))
      const size = all.reduce((s, x) => s + x.file.size, 0)
      msg.replaceChildren(`${key} est introuvable sur les disques de ce PC. Collez son chemin ci-dessus, ou `, btn(`copiez-le (${go(size)})`, () => copy(all, size)))
      return
    } catch (e) { msg.className = 'err'; msg.textContent = e.message; return }
  }
}

// follow attend que le modèle ajouté apparaisse, ou dit pourquoi il n'apparaît pas.
async function follow(path, said) {
  const msg = $('lmsg'), norm = p => p.replace(/[\\/]+/g, '/').toLowerCase(), want = norm(path), file = want.split('/').pop()
  const mine = p => p === want || p.startsWith(want + '/') || want.startsWith(p + '/')
  for (let i = 0; i < 45; i++) {
    const m = state.models.find(m => mine(norm(m.path))), n = (state.copying || []).find(n => n.name.toLowerCase() === file)
    msg.className = m && !m.error && m.decision.engine ? '' : m || n && n.why !== 'copie en cours' ? 'err' : ''
    if (m) { msg.textContent = m.error ? `${m.id} : ${m.error}` : m.decision.engine ? `${said} Il est prêt : ${m.id}.` : `${m.id} : ${m.decision.reason}`; return }
    msg.textContent = n ? `${n.name} : ${n.why}.` : said + ' Lecture du modèle...'
    if (n && n.why !== 'copie en cours') return
    await sleep(1000)
  }
  msg.className = 'err'; msg.textContent = said + ' Mais il n\'apparaît pas : voyez la liste « Sur ce PC » pour la raison.'
}

$('odir').onclick = () => api('/vs/folder', {}).catch(e => { $('lmsg').className = 'err'; $('lmsg').textContent = e.message })
$('journal').onclick = () => api('/vs/journal', {}).then(() => { $('selfmsg').textContent = '' }, e => { $('selfmsg').textContent = e.message })
$('quit').onclick = e => {
  const b = e.currentTarget
  if (!b.dataset.sure) { b.dataset.sure = 1; b.textContent = 'Confirmer : tout arrêter'; setTimeout(() => { delete b.dataset.sure; b.textContent = 'Quitter Hub-IA' }, 5000); return }
  api('/vs/quit', {}).catch(x => { $('selfmsg').textContent = x.message })
}
const look = all => api('/vs/search' + (all ? '?all=1' : ''), {}).catch(e => { $('lookmsg').textContent = e.message })
$('look').onclick = () => { api('/vs/rescan', {}).catch(() => {}); look() }
$('back').onclick = () => look(1)

function drawSearch() {
  const s = live.search || {}
  $('look').disabled = !!s.running; $('look').hidden = !state.scan_pc
  $('back').hidden = !s.hidden
  $('back').textContent = `Remettre les modèles retirés (${s.hidden})`
  const n = s.found ? `${s.found} modèle${s.found > 1 ? 's' : ''} trouvé${s.found > 1 ? 's' : ''} ailleurs sur ce PC, utilisé${s.found > 1 ? 's' : ''} sur place.` : ''
  $('lookmsg').textContent = s.running ? `Recherche de modèles dans ${s.where}... ${n}` : n
}

function drawUpdate() {
  $('self').hidden = !state.journal
  const u = live.update || {}, box = $('upd'), busy = ['checking', 'downloading', 'ready'].includes(u.status)
  $('up-badge').hidden = u.status !== 'available'
  const is = JSON.stringify(u) + state.version
  if (box.dataset.is === is) return
  box.dataset.is = is
  const kids = [el('p', '', `Hub-IA ${state.version || ''}` + ({checking: ', vérification...', current: ', à jour.', available: `. La version ${u.latest} est disponible.`, downloading: `. Téléchargement de la ${u.latest} : ${Math.floor((u.done || 0) / Math.max(1, u.total) * 100)} %`, ready: `. Redémarrage en version ${u.latest}, la page revient toute seule.`}[u.status] || '.'))]
  if (u.status === 'available' && u.notes) kids.push(el('div', 'mut small pre', u.notes))
  if (u.error) kids.push(el('p', 'err', u.error))
  const act = el('div', 'act'), say = el('p', 'err'), go = (k, b) => api('/vs/update/' + k, {}).catch(e => { b.disabled = false; say.textContent = e.message })
  if (u.status === 'available') {
    act.append(btn('Installer la mise à jour', e => { e.target.disabled = true; go('apply', e.target) }, 'p'))
    const a = el('a', '', 'Voir sur GitHub'); a.href = u.page; a.target = '_blank'; a.rel = 'noopener'; act.append(a)
  } else if (!busy) act.append(btn('Chercher une mise à jour', e => { e.target.disabled = true; go('check', e.target) }))
  kids.push(act, say); box.replaceChildren(...kids)
}

function copy(list, size) {
  const msg = $('lmsg')
  let base = 0
  const next = i => {
    if (i === list.length) { follow(state.models_dir + '/' + list[0].name, 'Copie terminée.'); return }
    const {file, name} = list[i], x = new XMLHttpRequest()
    x.open('PUT', `/vs/upload?name=${encodeURIComponent(name)}&size=${file.size}`)
    x.upload.onprogress = e => { msg.textContent = `Copie : ${Math.floor((base + e.loaded) / size * 100)} % de ${go(size)}` }
    x.onload = () => { if (x.status < 300) { base += file.size; next(i + 1) } else { msg.className = 'err'; try { msg.textContent = JSON.parse(x.response).error } catch { msg.textContent = 'La copie a échoué' } } }
    x.onerror = () => { msg.className = 'err'; msg.textContent = 'La copie a été interrompue' }
    x.send(file)
  }
  next(0)
}

$('lk').onsubmit = async e => {
  e.preventDefault()
  const msg = $('lmsg'), p = $('lp').value.trim()
  if (!p) return
  msg.className = ''
  try { const r = await api('/vs/locate', {path: p}); msg.textContent = r.models > 1 ? `${r.models} modèles ajoutés.` : 'Modèle ajouté.'; $('lp').value = '' } catch (x) { msg.className = 'err'; msg.textContent = x.message }
}

// Modèles

function usable() { return [...state.models.filter(m => m.decision.engine), ...state.ollama] }

let pickKey = null
function drawPick() {
  const list = usable(), key = list.map(m => m.id + m.traits).join() + picked
  if (key === pickKey) return
  pickKey = key
  picked = list.some(m => m.id === wanted) ? wanted : list.some(m => m.id === picked) ? picked : list[0]?.id || ''
  $('model').replaceChildren(...(list.length ? list : [{id: '', none: 1}]).map(m => { const o = el('option', '', m.none ? 'Aucun modèle' : m.id + (m.traits?.length ? ` (${m.traits.join(', ')})` : '')); o.value = m.id; o.selected = m.id === picked; return o }))
  if (!chat && !cur) drawChat()
}
const pick = id => { picked = wanted = localStorage.model = id; pickKey = null; drawPick(); drawRun() }
$('model').onchange = e => pick(e.target.value)

function speed(d) { return d.measured ? num(d.measured) + ' tok/s mesurés' : d.high ? `estimation ${num(d.low)} à ${num(d.high)} tok/s` : '' }

function place(d) {
  const parts = [['gpu', 'carte graphique'], ['ram', 'RAM'], ['disk', 'SSD']].filter(p => d.placement?.[p[0]])
  if (!parts.length) return []
  const bar = el('div', 'bar')
  for (const [k] of parts) { const s = el('span'); s.style.flex = d.placement[k]; s.style.background = `var(--${k})`; bar.append(s) }
  return [bar, el('div', 'mut small', parts.map(([k, n]) => n + ' ' + go(d.placement[k])).join(', '))]
}

const msgs = {}
function drawModels() {
  $('dir').textContent = state.models_dir
  $('old').hidden = !state.old_models_dir
  if (state.old_models_dir) $('old').textContent = 'Vos modèles déjà rangés ici restent utilisés, sans rien déplacer : ' + state.old_models_dir
  const box = $('mine'), out = []
  if (state.colibri_error) out.push(el('p', 'mut', 'colibrì indisponible : ' + state.colibri_error))
  for (const n of state.copying || []) out.push(el('p', n.why === 'copie en cours' ? 'mut' : 'err small', `${n.name} : ${n.why}.`))
  for (const m of [...state.models, ...state.ollama]) {
    const c = el('div', 'm'), d = m.decision, top = el('div', 'top')
    top.append(el('span', 'name', m.id), el('span', 'mut small', [m.arch, m.quant, go(m.size), m.vision && 'voit les photos', m.speech && 'voix', m.link && 'hors du dossier'].filter(Boolean).join(', ')))
    c.append(top)
    if (d) {
      if (d.engine) c.append(el('div', '', [d.engine === 'colibri' ? 'colibrì' : d.engine, modes[d.mode], speed(d)].filter(Boolean).join(', ')))
      c.append(...place(d))
      if (d.setting) c.append(el('div', 'mut small', `Réglage : ${d.setting}. Contexte : ${(m.context || 0).toLocaleString('fr-FR')} tokens.` + (m.untested ? ` ${m.untested} autre${m.untested > 1 ? 's' : ''} réglage${m.untested > 1 ? 's' : ''} à essayer.` : '')))
      c.append(el('div', 'mut small', d.reason))
      if (d.warning) c.append(el('div', 'err small', d.warning))
      const v = d.measured || d.high
      if (d.engine && v && v < 5 && !m.speech) {
        const h = el('div', 'act'), jump = f => () => { f(); $('hf').scrollIntoView({block: 'start'}) }
        h.append(btn('Voir des modèles rapides ici', jump(suggest)), btn('Voir ses versions plus compressées', jump(() => { $('hq').value = m.id.replace(/[-_.]((UD|i1)[-_])?(I?Q\d|F16|BF16).*$/i, ''); $('hf').requestSubmit() })))
        c.append(el('div', 'small', 'Lent sur ce PC. Un modèle MoE, qui ne lit que quelques experts par mot, va souvent bien plus vite. Une version plus compressée va plus vite aussi, mais répond un peu moins bien. Rien ne change sans vous.'), h)
      }
    } else c.append(el('div', 'mut small', 'De votre bibliothèque Ollama'))
    const act = el('div', 'act'), say = el('div', 'err')
    say.textContent = msgs[m.id] || ''
    const tell = t => { msgs[m.id] = t; say.textContent = t }
    if (!d || d.engine) act.append(btn('Discuter', () => { pick(m.id); open('') }, 'p'))
    if (d?.engine) act.append(btn('Chercher le réglage le plus rapide', () => api('/vs/bench', {model: m.id}).then(() => tell(''), e => tell(e.message))))
    if (d && !d.engine && !m.speech && !m.error && m.format !== 'checkpoint') act.append(btn('Chercher sa version GGUF', () => {
      $('hq').value = m.id.replace(/[-_.](\d+(\.\d+)?bpw|\d+bit|exl[23]|awq|gptq|onnx|mlx|int[48]|safetensors|instruct-\d+bit).*$/i, ''); $('hf').requestSubmit(); $('hf').scrollIntoView({block: 'start'})
    }))
    if (d) act.append(btn(m.link ? 'Retirer de la liste' : 'Supprimer du disque', async e => {
      if (!m.link && !e.target.dataset.sure) { e.target.dataset.sure = 1; e.target.textContent = `Effacer ${go(m.size)} pour de bon`; return }
      try { await api('/vs/models/remove', {model: m.id}) } catch (x) { tell(x.message) }
    }))
    c.append(act)
    if (m.levels?.length) c.append(squeezer(m, tell))
    if (d?.engine && !m.speech) act.append(btn('Petit examen', () => api('/vs/exam', {model: m.id}).then(() => tell('Examen lancé : 12 questions.'), e => tell(e.message))))
    if (m.exam) {
      const x = m.exam, t = el('details')
      t.append(el('summary', 'small', `Petit examen : ${x.good} sur ${x.total}` + (x.speed ? `, ${num(x.speed)} tok/s` : '')), ...(x.missed || []).map(q => el('div', 'mut small', q))); c.append(t)
    }
    const tried = Object.entries(m.speeds || {})
    if (tried.length > 1) { const t = el('details'); t.append(el('summary', 'small', 'Réglages essayés'), el('div', 'small', tried.map(([k, v]) => k + ' : ' + (v < 0 ? 'ne démarre pas ici' : num(v) + ' tok/s')).join('\n'))); c.append(t) }
    c.append(say); out.push(c)
  }
  if (!state.models.length && !state.ollama.length) out.push(el('p', '', live.search?.running ? 'Aucun modèle pour l\'instant, la recherche sur ce PC continue.' : 'Aucun modèle sur ce PC pour l\'instant.'))
  box.replaceChildren(...out)
}

// Compression : l'original reste, la version légère s'ajoute à côté.
function squeezer(m, tell) {
  const t = el('details'), best = m.levels.find(l => l.best) || m.levels[0], sel = el('select')
  sel.setAttribute('aria-label', 'Niveau de compression')
  const where = {gpu: 'tient sur la carte', ram: 'tient en mémoire', '': 'dépasse encore la mémoire'}
  for (const l of m.levels) { const o = el('option', '', `${l.name}, ${go(l.size)} : ${l.note}, ${where[l.fits]}` + (l.best ? ' (conseillé ici)' : '')); o.value = l.name; o.selected = l === best; sel.append(o) }
  t.append(el('summary', '', `Compresser ce modèle : ${go(m.size)} → ${go(best.size)}`), el('p', 'mut small', 'Plus léger, donc plus rapide sur un PC modeste. L\'original n\'est pas touché : comparez avec le petit examen, puis supprimez celui dont vous ne voulez plus.'), sel,
    btn('Compresser', () => api('/vs/compress', {model: m.id, level: sel.value}).then(() => tell(''), e => tell(e.message)), 'p'))
  t.open = opened.has(m.id); t.ontoggle = () => t.open ? opened.add(m.id) : opened.delete(m.id)
  return t
}
const opened = new Set()

function drawJobs() {
  const z = live.compress || {}, x = live.exam || {}, out = [], is = JSON.stringify([z, x]), box = $('jobs')
  if (box.dataset.is === is) return
  box.dataset.is = is
  const bar = p => { const b = el('div', 'bar'), s = el('span'); s.style.cssText = `background:var(--acc);width:${p}%`; b.append(s); return b }
  if (z.status === 'tool' || z.status === 'running') out.push(el('p', '', `Compression de ${z.model} en ${z.level} : ${z.done} %`), bar(z.done), btn('Arrêter', () => api('/vs/compress/stop', {})))
  if (z.status === 'done') out.push(el('p', '', `${z.result} est prêt : ${go(z.after)} au lieu de ${go(z.before)}. L'original est gardé.`))
  if (z.status === 'stopped') out.push(el('p', 'mut', 'Compression arrêtée, rien n\'a changé.'))
  if (z.status === 'error') out.push(el('p', 'err', 'Compression impossible : ' + z.error))
  if (x.model) out.push(el('p', '', `Petit examen de ${x.model} : question ${Math.min(x.done + 1, x.total)} sur ${x.total}`), bar(x.done / x.total * 100), btn('Arrêter', () => api('/vs/exam/stop', {})))
  if (x.error) out.push(el('p', 'err', 'Examen arrêté. ' + x.error))
  box.replaceChildren(...out)
}

$('apps-go').onclick = async () => {
  const box = $('apps')
  try {
    const l = await api('/vs/apps'), t = el('dl')
    for (const a of l) t.append(el('dt', '', a.name), el('dd', '', go(a.ram)))
    box.replaceChildren(l.length ? t : el('p', '', 'Aucun programme n\'occupe plus de 100 Mo.')); $('apps-go').textContent = 'Actualiser'
  } catch (e) { box.replaceChildren(el('p', 'err', e.message)) }
}

function drawRun() {
  const r = live.running, t = live.tune, x = []
  if (r.loading) x.push(`Charge ${r.loading}, ${span(Date.now() / 1000 - +new Date(r.since) / 1000)}`)
  else if (r.model) x.push(r.model + (r.active ? ' travaille' : ' est prêt'))
  if (r.model && picked && r.model !== picked && !r.loading) x.push(picked + ' prendra sa place au prochain message')
  if (live.pack?.status === 'running') x.push(`moteur NVIDIA ${Math.floor(live.pack.done / Math.max(1, live.pack.total) * 100)} %`)
  if (t) x.push(`essai de réglage ${t.done + 1} sur ${t.total}`)
  if (live.vram_free) x.push(((live.cards || []).length > 1 ? 'cartes ' : 'carte ') + go(live.vram_free) + ' libres')
  if (live.ram_free) x.push('RAM ' + go(live.ram_free) + ' libres')
  $('run').textContent = x.join(', ')
  $('free').hidden = !r.model && !r.loading
  if (!$('free').dataset.sure) $('free').textContent = t ? 'Arrêter l\'essai' : 'Libérer la mémoire'
}
$('free').onclick = async () => {
  const f = $('free')
  if (live.tune) { await api('/vs/bench/stop', {}); return }
  if (live.running.active && !f.dataset.sure) { f.dataset.sure = 1; f.textContent = 'Interrompre la réponse en cours ?'; setTimeout(() => { delete f.dataset.sure; drawRun() }, 5000); return }
  delete f.dataset.sure; await api('/vs/unload', {})
}

function drawDownloads() {
  const l = live.downloads || [], on = l.filter(d => d.status === 'running')
  $('dl-badge').hidden = !on.length
  if (on.length) $('dl-badge').textContent = Math.floor(on.reduce((s, d) => s + d.done, 0) / Math.max(1, on.reduce((s, d) => s + d.total, 0)) * 100) + ' %'
  $('downloads').replaceChildren(...l.filter(d => d.status !== 'done').map(d => {
    const c = el('div', 'm'), top = el('div', 'top'), bar = el('div', 'bar'), s = el('span'), act = el('div', 'act')
    const left = d.speed > 1e4 ? `, ${num(d.speed / 1e6)} Mo/s, encore ${span((d.total - d.done) / d.speed)}` : ''
    top.append(el('span', 'name', d.name), el('span', 'mut small', `${go(d.done)} sur ${go(d.total)}` + (d.status === 'paused' ? ', en pause' : d.status === 'running' ? left : '')))
    s.style.cssText = `background:var(--acc);width:${d.done / Math.max(1, d.total) * 100}%`; bar.append(s)
    const a = k => () => api('/vs/downloads/' + k, {id: d.id}).catch(e => { $('lmsg').textContent = e.message })
    act.append(d.status === 'running' ? btn('Pause', a('pause')) : btn('Reprendre', a('resume')), btn('Annuler', a('remove')))
    c.append(top, bar); if (d.error) c.append(el('div', 'err', d.error)); c.append(act)
    return c
  }))
}

// Hugging Face

let ask = 0
async function hub(path, wait) {
  const mine = ++ask, box = $('hits')
  box.replaceChildren(el('p', 'mut', wait))
  try {
    const l = await api(path)
    if (mine === ask) box.replaceChildren(...(l.length ? l.map(hit) : [el('p', 'mut', 'Aucun résultat.')]))
  } catch (e) { if (mine === ask) box.replaceChildren(el('p', 'err', e.message)) }
}
const suggest = () => hub('/vs/hub/suggest', 'Hub-IA compare les modèles du moment à votre PC, cela prend quelques secondes...')
$('suggest').onclick = suggest
$('hf').onsubmit = e => {
  e.preventDefault()
  const q = $('hq').value.trim()
  if (/^(https?:\/\/)?[^\s/]*\/?[\w.-]+\/[\w.-]+/.test(q) && q.includes('/')) { ask++; $('hits').replaceChildren(hit({id: q.replace(/^https?:\/\/[^/]+\//, '').split('/').slice(0, 2).join('/'), sizable: true}, true)); return }
  hub(`/vs/hub/search?q=${encodeURIComponent(q)}${$('hall').checked ? '&all=1' : ''}`, 'Recherche...')
}

function hit(h, now) {
  const c = el('div', 'm'), top = el('div', 'top'), more = el('div')
  const p = h.gguf?.total || h.safetensors?.total
  top.append(el('span', 'name', h.id), el('span', 'mut small', [p && num(p / 1e9) + ' milliards de paramètres', h.downloads && num(h.downloads) + ' téléchargements', h.vision && 'voit les photos', h.gated && 'licence à accepter'].filter(Boolean).join(', ')))
  c.append(top)
  if (h.no) c.append(el('div', 'err small', 'Ne marchera pas ici : ' + h.no))
  if (h.best) c.append(el('div', '', `${h.best.quant || h.best.name}, ${go(h.best.size)}, ${modes[h.best.decision.mode]}, ${speed(h.best.decision)}`))
  const see = async () => {
    more.replaceChildren(el('p', 'mut', 'Lecture de la fiche et de l\'en-tête du modèle...'))
    try { more.replaceChildren(...sheet(await api('/vs/hub/repo?id=' + encodeURIComponent(h.id)))) } catch (e) { more.replaceChildren(el('p', 'err', e.message)) }
  }
  if (now === true) see(); else { const a = el('div', 'act'); a.append(btn(h.no ? 'Chercher une autre version' : 'Voir les versions', see)); c.append(a) }
  c.append(more)
  return c
}

function sheet(r) {
  const out = []
  if (r.no) out.push(el('p', 'err', 'Ne marchera pas ici : ' + r.no))
  const row = o => {
    const d = el('div', 'of'), t = el('div'), b = btn('Télécharger', async () => {
      b.disabled = true
      try { await api('/vs/downloads', {repo: r.id, name: o.name}); b.textContent = 'Lancé' } catch (e) { b.disabled = false; t.append(el('div', 'err small', e.message)) }
    }, o.pick ? 'p' : '')
    b.disabled = !o.fits || !o.decision.engine
    t.append(el('span', o.pick ? 'pick' : 'name', (o.quant || o.name) + (o.pick ? ', conseillé sur ce PC' : '')), el('div', 'mut small', [go(o.size), o.decision.engine ? modes[o.decision.mode] : o.decision.reason, speed(o.decision), !o.fits && 'pas assez de place sur le disque'].filter(Boolean).join(', ')))
    d.append(t, b); return d
  }
  const offers = r.offers || [], best = offers.filter(o => o.pick), rest = offers.filter(o => !o.pick).reverse()
  if (r.offers?.length) out.push(el('p', 'mut small', [r.arch, r.params && num(r.params / 1e9) + ' milliards de paramètres', r.moe && 'MoE', r.mtp && 'prédiction multi-tokens', r.vision && 'voit les photos'].filter(Boolean).join(', ')))
  out.push(...best.map(row))
  if (rest.length > 4 && best.length) { const d = el('details'); d.append(el('summary', '', `${rest.length} autres versions`), ...rest.map(row)); out.push(d) } else out.push(...rest.map(row))
  if (r.alternatives?.length) out.push(el('p', '', 'Versions GGUF du même modèle :'), ...r.alternatives.map(x => hit(x)))
  return out
}

function drawPC() {
  const m = state.machine
  if (!m) return
  const l = el('dl'), add = (k, v) => l.append(el('dt', '', k), el('dd', '', v))
  add('Processeur', `${m.cpu || 'inconnu'}, ${m.physical} cœurs utilisés pour le calcul`)
  const cards = m.gpus || [], used = cards.filter(g => !g.why)
  if (!cards.length) add('Carte graphique', m.shared ? 'puce du processeur, essayée par le réglage automatique' : 'aucune carte dédiée détectée')
  cards.forEach((g, i) => { add(cards.length > 1 ? `Carte graphique ${i + 1}` : 'Carte graphique', ''); l.lastChild.append(g.name + ', ' + gib(g.vram), g.why ? el('div', 'err', 'Ne sert pas : ' + g.why) : cardNow(g)) })
  if (used.length > 1) add('Cartes réunies', `${used.length} cartes, ${gib(used.reduce((s, g) => s + g.vram, 0))} réunis. ` + (state.several ? 'Un modèle trop gros pour une seule est partagé entre elles.' : 'llama.cpp ne dit pas comment les nommer : il les partage à sa façon.'))
  add('RAM', `${go(m.ram)}, ${num(m.ram_gbs)} Go/s mesurés`)
  add('SSD', `${num(m.disk_gbs)} Go/s ${m.disk_measured ? 'mesurés' : '(supposé)'}, ${go(m.disk_free)} libres`)
  add('llama.cpp', state.engines['llama.cpp'] || 'introuvable'); add('colibrì', state.engines.colibri || 'introuvable : ' + state.colibri_error)
  add('Depuis un autre appareil', state.lan ? state.lan + ' (même réseau, sans mot de passe)' : 'non : Hub-IA ne répond qu\'à ce PC')
  add('Dictée', state.voice.ready ? state.voice.model : 'pas encore installée')
  add('Réglage automatique', state.auto_tune ? 'activé : les réglages sont essayés quand le modèle chargé ne sert plus depuis 90 s' : 'désactivé dans hub-ia.json')
  const g = used.reduce((s, x) => s + Math.max(0, x.vram - 1e9), 0), r = Math.max(0, m.ram - Math.max(4e9, m.ram * .12))
  const p = el('p', '', `Hub-IA met d'abord le modèle sur ${used.length > 1 ? 'les cartes' : 'la carte'} (jusqu'à ${go(g)}), puis en RAM (jusqu'à ${go(g + r)} en tout). Au-delà, le surplus est lu sur le SSD au fur et à mesure : un MoE reste rapide, un modèle dense ralentit.`)
  $('pc').replaceChildren(l, p)
  if (document.activeElement !== $('pt') && !$('pt').dataset.set) { $('pt').value = state.prefs || ''; $('pt').dataset.set = 1 }
  drawCards()
}

// La mémoire d'une carte est vendue en puissances de deux : 12 288 Mio s'appellent 12 Go.
const gib = b => Math.round(b / 2 ** 30) + ' Go'

// Ce que chaque carte fait en ce moment : mis à jour toutes les 4 s pour NVIDIA.
function cardNow(g) {
  const d = el('div', 'mut small')
  d.dataset.card = g.vendor === 'NVIDIA' ? g.index : ''; d.dataset.vram = g.vram; d.dataset.dev = g.device || ''
  return d
}

function drawCards() {
  for (const d of document.querySelectorAll('[data-card]')) {
    const c = d.dataset.card && (live.cards || []).find(c => c.index === +d.dataset.card), by = d.dataset.dev.startsWith('CUDA') ? 'CUDA' : d.dataset.dev.startsWith('Vulkan') ? 'Vulkan' : ''
    d.textContent = [by && 'avec ' + by, c && `${go(Math.max(0, d.dataset.vram - c.free))} occupés, ${c.load} % d'activité`].filter(Boolean).join(', ')
  }
  const p = live.pack || {}, box = $('pack')
  box.hidden = !p.status && !p.note
  if (box.hidden) return
  const kids = []
  if (p.status === 'running') {
    const bar = el('div', 'bar'), s = el('span')
    s.style.cssText = `background:var(--acc);width:${p.done / Math.max(1, p.total) * 100}%`; bar.append(s)
    kids.push(el('p', '', `Hub-IA installe le moteur de votre carte NVIDIA : ${go(p.done || 0)} sur ${go(p.total)}. Une seule fois. En attendant, elle passe par Vulkan.`), bar)
  }
  if (p.status === 'done') kids.push(el('p', '', 'Le moteur de votre carte NVIDIA est installé. Le prochain message l\'utilise.'))
  if (p.status === 'stopped') kids.push(el('p', '', 'Installation du moteur NVIDIA arrêtée. Elle reprendra où elle en était.'))
  if (p.error) kids.push(el('p', 'err', p.error + (p.status === 'running' ? '. Nouvel essai bientôt.' : '')))
  if (p.note) kids.push(el('p', '', p.note))
  const go2 = k => () => api('/vs/pack' + k, {}).catch(e => box.append(el('p', 'err', e.message)))
  if (p.status === 'running') kids.push(btn('Arrêter', go2('/stop')))
  if (p.status === 'stopped' || p.status === 'error') kids.push(btn('Reprendre', go2('')))
  if (box.dataset.is !== JSON.stringify(p)) { box.dataset.is = JSON.stringify(p); box.replaceChildren(...kids) }
}
$('pf').onsubmit = async e => { e.preventDefault(); try { await api('/vs/prefs', {text: $('pt').value}); $('pmsg').textContent = 'Enregistré : la prochaine question en tient compte.' } catch (x) { $('pmsg').textContent = x.message } }
$('tk').onsubmit = async e => { e.preventDefault(); try { const r = await api('/vs/hub/token', {token: $('tv').value}); $('tv').value = ''; $('tmsg').textContent = r.token ? 'Jeton enregistré.' : 'Jeton effacé.' } catch (x) { $('tmsg').textContent = x.message } }

// Mode agent : réglages

let agset = null
async function loadAgent() {
  try { const r = await api('/vs/agent'); agset = r; drawAgent(r) } catch (e) { $('amsg').textContent = e.message }
}
function drawAgent(r) {
  const s = r.settings || {}
  $('afdir').value = s.folder || ''
  $('aauto').checked = !!s.auto
  $('atools').textContent = 'Scanner réseau et SSH intégrés à Hub-IA : rien à installer.'
  $('azones').replaceChildren(...(s.zones || []).map((z, i) => {
    const d = el('div', 'of')
    d.append(el('span', '', (z.name ? z.name + ' — ' : '') + z.addr), btn('Retirer', () => { s.zones.splice(i, 1); saveAgent(s) }))
    return d
  }))
  $('aservers').replaceChildren(...(s.servers || []).map((v, i) => {
    const d = el('div', 'of')
    d.append(el('span', '', `${v.name} (${v.user}@${v.host}:${v.port})`), btn('Retirer', () => { s.servers.splice(i, 1); saveAgent(s) }))
    return d
  }))
}
async function saveAgent(s) {
  try { await api('/vs/agent', s); agset.settings = s; drawAgent(agset); $('amsg').textContent = 'Enregistré.' }
  catch (e) { $('amsg').textContent = e.message; loadAgent() }
}
$('afolder').onsubmit = e => { e.preventDefault(); const s = agset.settings; s.folder = $('afdir').value.trim(); saveAgent(s) }
$('aauto').onchange = e => { const s = agset.settings; s.auto = e.target.checked; saveAgent(s) }
$('azone').onsubmit = e => {
  e.preventDefault(); const s = agset.settings; s.zones = s.zones || []
  s.zones.push({name: $('azname').value.trim(), addr: $('azaddr').value.trim()}); $('azname').value = $('azaddr').value = ''; saveAgent(s)
}
$('aserver').onsubmit = async e => {
  e.preventDefault(); const s = agset.settings
  const host = $('ashost').value.trim(), port = +$('asport').value || 22
  $('amsg').textContent = 'Lecture de l\'empreinte du serveur...'
  try {
    const r = await api('/vs/agent/keyscan', {host, port})
    if (!confirm('Empreinte de ' + host + ' :\n\n' + r.fingerprints + '\n\nAjouter ce serveur seulement si elle correspond à la vôtre.')) { $('amsg').textContent = 'Serveur non ajouté.'; return }
    s.servers = s.servers || []
    s.servers.push({name: $('asname').value.trim() || host, host, port, user: $('asuser').value.trim(), key: $('askey').value.trim(), keys: r.keys})
    $('asname').value = $('ashost').value = $('asuser').value = $('askey').value = ''; $('asport').value = 22
    saveAgent(s)
  } catch (x) { $('amsg').textContent = x.message }
}

// Base de connaissances « Savoir »

const kinds = {scan: 'Scan', recherche: 'Recherche', page: 'Page', conversation: 'Conversation', note: 'Note'}
async function loadSavoir(q) {
  try {
    const r = await api('/vs/savoir' + (q ? '?q=' + encodeURIComponent(q) : ''))
    $('skeepall').checked = !!r.keep_all
    $('scount').textContent = r.count ? r.count + (r.count > 1 ? ' fiches gardées' : ' fiche gardée') : 'La base est vide pour le moment.'
    drawFiches(r.fiches || [])
  } catch (e) { $('smsg').textContent = e.message }
}
function drawFiches(list) {
  $('sfiches').replaceChildren(...list.map(f => {
    const d = el('details', 'step')
    const sum = el('summary')
    const when = (f.at || '').slice(0, 10)
    sum.append(el('span', 'tool', `[${kinds[f.kind] || f.kind}${when ? ', ' + when : ''}] ${f.title || '(sans titre)'}`))
    d.append(sum)
    if (f.text) { const pre = el('pre'); pre.append(el('code', '', f.text)); d.append(pre) }
    d.append(btn('Supprimer', async () => { await api('/vs/savoir/fiche/' + f.id, undefined, 'DELETE').catch(e => note(e.message)); loadSavoir($('sq').value.trim()) }))
    return d
  }))
}
$('ssearch').onsubmit = e => { e.preventDefault(); loadSavoir($('sq').value.trim()) }
$('skeepall').onchange = async e => {
  try { await api('/vs/savoir/keepall', {keep_all: e.target.checked}); $('smsg').textContent = 'Enregistré.' }
  catch (x) { $('smsg').textContent = x.message; loadSavoir($('sq').value.trim()) }
}
$('sclear').onclick = async () => {
  if (!confirm('Effacer toute la base de connaissances ? Cela ne touche pas vos conversations.')) return
  try { await api('/vs/savoir/clear', {}); loadSavoir('') } catch (x) { $('smsg').textContent = x.message }
}
$('go-savoir').onclick = () => { show('savoir'); loadSavoir('') }

$('new').onclick = () => open('')
$('go-models').onclick = () => show('models')
$('go-agent').onclick = () => { show('agent'); loadAgent() }
$('go-pc').onclick = () => show('pc')
$('menu').onclick = () => document.body.classList.add('menu')
$('close-side').onclick = () => document.body.classList.remove('menu')
open(location.hash.slice(1))
