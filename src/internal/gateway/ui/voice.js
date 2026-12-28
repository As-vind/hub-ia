'use strict'
// L'écran de la conversation à voix haute : l'auréole de Jarvis 2, ce qui se dit, et l'accord
// à donner quand Hub-IA veut agir. La conversation elle-même est dans app.js (« talking »).

const halo = {orb: null, raf: 0, look: '', dpr: 1, calm: matchMedia('(prefers-reduced-motion: reduce)').matches ? .25 : 1}

// L'auréole pèse 580 Ko : elle n'est chargée qu'à la première conversation.
const haloCode = () => globalThis.AureoleJarvis ? Promise.resolve() : new Promise((ok, no) => {
  const s = el('script'); s.src = '/ui/aureole.min.js'; s.onload = ok; s.onerror = no; document.head.append(s)
})

async function openVoice() {
  $('voice').hidden = false
  for (const e of [$('side'), document.querySelector('main')]) e.inert = true // le clavier reste sur cet écran
  $('heard').textContent = ''; script([]); $('end').focus()
  try {
    await haloCode()
    if ($('voice').hidden) return
    halo.orb ??= new AureoleJarvis.Aureole($('orb'))
  } catch { return } // sans WebGL 2, la conversation marche quand même, sans auréole
  halo.dpr = Math.min(devicePixelRatio, 2); halo.look = ''
  let before = performance.now(), t = 0, frames = 0, spent = 0
  const size = () => { halo.orb.taille(innerWidth, innerHeight, halo.dpr); halo.look = '' }
  onresize = size; size(); aim('ecoute'); halo.orb.image(0, 0, true) // déjà en place, sans glisser depuis un coin
  const draw = now => {
    const dt = Math.min(.1, Math.max(0, now - before) / 1000); before = now; t += dt * halo.calm
    // Si le PC peine, l'image est moins fine : le modèle a besoin de la carte.
    frames++
    if ((spent += dt) > 2) { if (frames / spent < 40 && halo.dpr > .75) { halo.dpr *= .75; size() } frames = spent = 0 }
    const [look, level] = mood(t), where = look + $('consent').hidden + !shown.length
    if (where !== halo.look) { halo.look = where; halo.orb.definirEtat(look); aim(look) }
    halo.orb.niveau = level; halo.orb.image(t, dt)
    halo.raf = requestAnimationFrame(draw)
  }
  cancelAnimationFrame(halo.raf); halo.raf = requestAnimationFrame(draw)
}

function closeVoice() {
  if ($('voice').hidden) return
  cancelAnimationFrame(halo.raf); onresize = null
  $('voice').hidden = true; $('consent').hidden = true
  for (const e of [$('side'), document.querySelector('main')]) e.inert = false
  $('talk').focus()
}

function aim(look) {
  const w = innerWidth, h = innerHeight, small = w <= 820
  const reads = !$('consent').hidden || shown.length > 0 // du texte dessous : plus petite et plus haute, sans le toucher
  const size = reads ? Math.min(w * .22, h * .14) : look === 'parole' ? Math.min(w * (small ? .24 : .118), h * (small ? .19 : .23)) : Math.min(w * (small ? .36 : .18), h * (small ? .21 : .3))
  halo.orb.viser({x: w / 2, y: h * (reads ? .2 : .4), rayon: size})
}

// mood rend la forme de l'auréole et son volume.
function mood(t) {
  const J = AureoleJarvis, r = reading
  if (talking?.mic && talking.open) return ['ecoute', J.niveauMicro(talking.mic)]
  if (!talking || !$('consent').hidden) return ['repos', 0]
  if (r?.simulated) return ['parole', J.niveauVoixSimulee(t)]
  if (r && sound.currentTime < r.until && r.lines.some(l => l.at <= sound.currentTime)) return ['parole', J.niveauVoix(loud())]
  return ['parole', J.niveauReflexion(t)] // réflexion : la même forme, presque calme
}

// script affiche la réponse entière à mesure qu'elle s'écrit ; spotlight éclaire la phrase dite.
const refs = /\s?\[\d{1,2}(?:\s*,\s*\d{1,2})*\]/g // renvois aux sources, inutiles ici
let shown = [], lit = -1
function script(list) {
  const box = $('spoken'), next = list.map(t => t.replace(refs, ''))
  if (next.length < shown.length || !next.length) { box.replaceChildren(); shown = []; lit = -1 }
  next.forEach((t, i) => {
    if (shown[i] === t) return
    const n = el('div'); n.append(t ? block(t) : el('p', '', '(code à lire dans la conversation)'))
    if (box.children[i]) box.children[i].replaceWith(n); else box.append(n)
  })
  shown = next
}
function spotlight(i) {
  if (i === lit) return
  const box = $('spoken'), n = box.children[i]
  box.children[lit]?.classList.remove('now'); lit = i
  if (n) { n.classList.add('now'); box.scrollTo({top: n.offsetTop - box.clientHeight / 3, behavior: 'smooth'}) }
}

// spokenNow suit la voix : elle parle vraiment, ou elle calcule encore.
function spokenNow() {
  const r = reading, line = r && sound.currentTime < r.until && r.lines.findLast(l => l.at <= sound.currentTime)
  if (line) { spotlight(line.k); said(speaking, true) }
  return !!line || !!r?.simulated
}

// ears mesure la voix de l'IA juste avant les haut-parleurs.
let ears = null, tape = null // tape garde les 0,7 dernières secondes jouées, pour retrouver l'écho dans le micro
function loud() {
  if (!ears) {
    ears = sound.createAnalyser(); ears.fftSize = 2048; ears.connect(sound.destination)
    tape = sound.createAnalyser(); tape.fftSize = 32768; ears.connect(tape)
  }
  return ears
}

// consent montre l'action en attente et rend vrai si elle est autorisée. Un clic, jamais la voix :
// une parole mal comprise, ou celle d'une autre personne, ne doit rien lancer.
function consent(k, step) {
  $('wants').textContent = step.title
  $('risks').replaceChildren(...(step.warnings || []).map(w => el('p', '', '⚠ ' + w)))
  said('J\'attends votre accord'); script([]); $('consent').hidden = false; $('deny').focus()
  return new Promise(ok => {
    const end = v => { $('consent').hidden = true; $('allow').onclick = $('deny').onclick = null; ok(v) }
    $('allow').onclick = () => end(true); $('deny').onclick = () => end(false)
    k.abort.signal.addEventListener('abort', () => end(undefined), {once: true})
  })
}

// Une réponse à voix haute, qu'on peut couper en parlant.

// answerAloud lit la réponse i et demande les accords. over : elle est finie ; held : elle se tait
// parce qu'on parle ; cut : elle est abandonnée ; failed : la raison d'un échec.
function answerAloud(k, i) {
  const turn = {i, id: cur, over: false, held: false, cut: false, failed: '', asking: false, lapses: 0}
  said('Je réfléchis', true)
  turn.done = (async () => {
    for (;;) {
      await read(i)
      if (turn.cut || talking !== k) return
      const m = chat?.messages[i]
      if (cur !== turn.id) { endTalk(); return }
      if (m?.status === 'error') turn.failed = m.error
      if (m?.status !== 'waiting') return
      turn.asking = true
      const yes = await consent(k, m.steps.at(-1))
      if (talking !== k) return
      said('Je réfléchis', true)
      await api(`/vs/chats/${turn.id}/${yes ? 'approve' : 'refuse'}`, {})
      while (talking === k && chat?.messages[i]?.status === 'waiting') await sleep(50)
      turn.asking = false
    }
  })().catch(e => { turn.failed = e.message }).finally(() => { turn.over = true })
  return turn
}

// hold fait taire la voix dès qu'une parole semble commencer. Rien n'est perdu : letGo la reprend
// où elle en était si c'était un bruit ou son propre écho.
function hold(turn) {
  turn.held = true; sound.suspend(); globalThis.speechSynthesis?.pause(); said(listening, true)
}
function letGo(turn, lapse) {
  if (!turn?.held || turn.cut) return
  turn.held = false
  if (lapse) { turn.lapses++; if (talking) talking.leak = Math.min(1, Math.max(talking.leak, turn.leak || 0)) } // c'était l'écho : il faudra plus fort
  sound.resume(); globalThis.speechSynthesis?.resume(); if (!turn.over) said(reading?.lines.length ? speaking : 'Je réfléchis', true)
}
// cutOff abandonne la réponse : lecture coupée, et le modèle cesse d'écrire.
function cutOff(turn) {
  if (turn.cut) return
  turn.cut = true
  if (!turn.over) cut()
  said(listening)
}

const halts = /^\W*(?:(?:ok|non|mais|bon|allez)\W+)?(?:stop|arr[êe]te[sz]?(?:-toi|-vous)?|tais-toi|taisez-vous|chut|silence|attends|attendez|pause|ça suffit|c'est bon)(?:\W+(?:stop|merci|s'il te pla[îi]t|s'il vous pla[îi]t))?\W*$/iu
// Sur un bruit, whisper le décrit (« [Musique] ») ou récite des génériques de sous-titres.
const isSpeech = t => /[\p{L}\p{N}]/u.test(t.replace(/\[[^\]]*\]|\([^)]*\)|\*[^*]*\*/g, '')) && !/sous-titr|amara\.org|radio-canada|merci d'avoir regard/i.test(t)

const words = t => t.toLowerCase().normalize('NFD').replace(/\p{M}/gu, '').match(/[\p{L}\p{N}]+/gu) || []
// isEcho : le micro a repris ce que la voix disait à l'instant.
function isEcho(text, turn) {
  if (halts.test(text) || !turn.said) return false
  const w = words(text), own = new Set(words(turn.said))
  return w.length > 0 && w.filter(x => own.has(x)).length >= w.length * .7
}

const rms = d => { let s = 0; for (const x of d) s += x * x; return Math.sqrt(s / d.length) }

// slow ramène un son à 8 kHz environ : assez pour une voix, six fois moins de calcul.
function slow(d, rate) {
  const step = Math.max(1, Math.round(rate / 8000)), out = new Float32Array(Math.floor(d.length / step))
  let mean = 0
  for (let i = 0; i < out.length; i++) { for (let j = 0; j < step; j++) out[i] += d[i * step + j] / step; mean += out[i] / out.length }
  for (let i = 0; i < out.length; i++) out[i] -= mean
  return out
}

// match cherche dans played, entre les retards lo et hi, le passage qui ressemble le plus à x.
function match(x, played, lo, hi, sum) {
  const n = x.length, last = played.length - n
  let best = {score: 0, lag: -1, gain: 0}
  for (let lag = Math.max(0, lo); lag <= Math.min(last, hi); lag++) {
    const from = last - lag, e = sum[from + n] - sum[from]
    if (e < 1e-7) continue
    let c = 0
    for (let i = 0; i < n; i++) c += x[i] * played[from + i]
    if (c * c / e > best.score) best = {score: c * c / e, lag, gain: c / e}
  }
  return best
}

// unecho retire du micro ce que les haut-parleurs viennent de jouer, puis ses reflets dans la pièce.
// Une voix ressemble toujours un peu à une autre : le retard doit donc être retrouvé quatre fois de
// suite avant qu'on ôte quoi que ce soit. way le garde d'une écoute à l'autre.
function unecho(mic, played, way) {
  const n = mic.length, last = played.length - n, x = mic.slice(), enough = .3 * n * rms(mic) ** 2, sum = new Float64Array(played.length + 1)
  for (let i = 0; i < played.length; i++) sum[i + 1] = sum[i] + played[i] * played[i]
  let m = way.lag >= 0 ? match(x, played, way.lag - 240, way.lag + 240, sum) : null
  if (!m || m.score < enough) {
    const any = match(x, played, 0, last, sum)
    if (any.score >= enough) {
      way.times = Math.abs(any.lag - way.guess) < 240 ? way.times + 1 : 1; way.guess = any.lag
      if (way.times >= 4) { way.lag = any.lag; m = any }
    }
  }
  if (!m || m.score < enough) return x
  const lag = way.lag = m.lag
  for (let pass = 0; pass < 4 && m.lag >= 0; pass++) {
    for (let i = 0; i < n; i++) x[i] -= m.gain * played[last - m.lag + i]
    m = match(x, played, lag - 160, lag + 400, sum)
  }
  return x
}

// voiced reconnaît une voix à sa hauteur, de 70 à 400 Hz : un clavier ou un souffle n'en a pas.
function voiced(x, f = 8000) {
  const n = x.length, lo = Math.floor(f / 400), hi = Math.min(Math.ceil(f / 70), n >> 1), m = n - hi
  for (let lag = lo; lag <= hi; lag++) {
    let c = 0, a = 1e-9, b = 1e-9
    for (let i = 0; i < m; i++) { const p = x[i], q = x[i + lag]; c += p * q; a += p * p; b += q * q }
    if (c > .6 * Math.sqrt(a * b)) return true
  }
  return false
}

// hear enregistre jusqu'à 1,2 s de silence après la parole ; le seuil suit le bruit de la pièce.
// Pendant une réponse (turn), une voix qui commence la fait taire aussitôt. Si elle continue alors
// que les haut-parleurs se sont tus, ce n'est pas un écho : la réponse est abandonnée.
async function hear(k, turn) {
  k.ctx ??= new AudioContext() // à part : celui de la voix se met en pause
  const src = k.ctx.createMediaStreamSource(k.stream), an = k.ctx.createAnalyser(), rate = k.ctx.sampleRate, data = new Float32Array(an.fftSize = 4096), out = new Float32Array(2048), past = new Float32Array(32768)
  k.mic = an; k.leak ??= .15; k.learnt ??= 0 // part de la voix de l'IA que le micro reprend, apprise en l'écoutant
  src.connect(an); k.stream.getTracks().forEach(t => { t.enabled = true })
  let floor = k.floor ?? .01, heard = 0, quiet = 0, from = 0, run = 0, tones = 0, miss = 0, peak = 0, seen = 0, sure = 0, heldAt = 0, loudly = false, parts, mr, began
  const start = () => { parts = []; const p = parts; mr = new MediaRecorder(k.stream); mr.ondataavailable = e => p.push(e.data); mr.start(); began = performance.now() }
  const finish = () => new Promise(ok => { mr.onstop = ok; mr.stop() })
  const clip = async () => { await finish(); return {blob: new Blob(parts, {type: mr.mimeType}), from: Math.max(0, from)} }
  const tail = () => loudly ? 300 + (sound.outputLatency || 0) * 1000 : 0 // la fin du son court encore dans la pièce
  let t0 = performance.now(), prev = t0, free = !turn || turn.over // free : aucune réponse en cours
  start()
  try {
    for (;;) {
      await sleep(40)
      if (talking !== k) { await finish(); return null }
      const now = performance.now(), dt = Math.min(200, now - prev); prev = now
      an.getFloatTimeDomainData(data)
      let v = rms(data.subarray(2048)), voice = slow(data.subarray(2048), rate) // les 43 dernières millisecondes
      if (!free && turn.over && !turn.held) { // la réponse vient de finir : écoute ordinaire
        if (turn.failed) { await finish(); return null }
        free = true; t0 = now; said(listening)
      }
      k.open = free || turn.held
      if (free) {
        const loud = v > Math.max(.008, floor * 3)
        if (!loud) floor += (v - floor) * .05
        if (loud) { if (!heard) from = (now - began) / 1000 - .5; heard += dt; quiet = 0 } else quiet += dt
        if (heard < 200 && quiet > 600) heard = 0 // un choc, une porte
        if (heard && quiet > 1200) return await clip()
        if (!heard && now - t0 > 12e4) { await finish(); return null }
        if (!heard && now - began > 2e4) { await finish(); start() }
        continue
      }
      if (turn.held) {
        const loud = v > Math.max(.008, floor * 3)
        if (loud) { heard += dt; quiet = 0 } else quiet += dt
        if (loud && now - heldAt > tail() && voiced(voice)) sure += dt
        if (sure >= 350) cutOff(turn)
        if (quiet > (turn.cut ? 1200 : 600)) {
          turn.leak = loudly ? seen : 0; turn.brief = loudly && sure < 120
          return await clip()
        }
        continue
      }
      const plays = spokenNow()
      loud().getFloatTimeDomainData(out)
      peak = Math.max(plays ? reading?.simulated ? .1 : rms(out) : 0, peak * Math.pow(.5, dt / 150)) // l'écho arrive un peu après le son
      const echo = peak > .004
      if (echo && plays && !reading.simulated && v > Math.max(.01, floor * 3)) {
        tape.getFloatTimeDomainData(past)
        const rest = unecho(slow(data, rate), slow(past, sound.sampleRate), k.way ??= {lag: -1, guess: -1e4, times: 0}), end = rest.subarray(rest.length >> 1)
        v *= Math.min(1, rms(end) / Math.max(rms(voice), 1e-6)); voice = end
      }
      const ratio = v / Math.max(peak, .004)
      const limit = Math.max(.01, floor * 3, echo ? Math.min(.3, k.leak * peak * 1.8) : 0)
      const hit = !turn.asking && !(echo && (k.learnt < 1000 || turn.lapses > 2 || reading?.simulated)) && v > limit // la première seconde sert à apprendre l'écho ; voix de Windows, qu'on ne sait pas retirer, ou trop de fausses alertes : reste le bouton
      const tone = hit && voiced(voice)
      if (hit) { if (!run) { from = (now - began) / 1000 - (echo ? .2 : .5); seen = 0 } run += dt; tones = Math.max(0, tones + (tone ? dt : -dt / 4)); miss = 0; if (echo) seen = Math.max(seen, ratio) }
      else {
        if ((miss += dt) > 120) run = tones = 0
        if (echo) { k.learnt += dt; k.leak += (ratio - k.leak) * (ratio > k.leak ? .1 : .02) }
      }
      if (!echo && !tone) floor += (v - floor) * (v < floor * 3 ? .05 : .01) // un ventilateur qui démarre finit par être ignoré
      if (run >= 160 && tones >= 80) { // assez long, et une vraie voix : ni choc ni clavier
        turn.said = (reading?.lines || []).filter(l => l.at <= sound.currentTime).slice(-3).map(l => l.text).join(' ')
        loudly = echo; heard = run; quiet = 0; sure = 0; heldAt = now; hold(turn); k.open = true
      } else if (!run && now - began > 2e4) { await finish(); start() }
    }
  } finally { src.disconnect(); k.mic = null; k.open = false; k.floor = floor; k.stream.getTracks().forEach(t => { t.enabled = false }) }
}
