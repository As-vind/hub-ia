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
  $('heard').textContent = $('spoken').textContent = ''; $('end').focus()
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
    const [look, level] = mood(t), where = look + $('consent').hidden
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
  const w = innerWidth, h = innerHeight, asks = !$('consent').hidden, speaks = look === 'parole' || asks // plus petite et plus haute quand il y a à lire
  halo.orb.viser({x: w / 2, y: h * (asks ? .27 : .4), rayon: w <= 820 ? speaks ? Math.min(w * .24, h * .19) : Math.min(w * .36, h * .21) : speaks ? Math.min(w * .118, h * .23) : Math.min(w * .18, h * .3)})
}

// mood rend la forme de l'auréole et son volume, et tient à jour la phrase affichée.
function mood(t) {
  const J = AureoleJarvis, r = reading
  if (talking?.mic) return ['ecoute', J.niveauMicro(talking.mic)]
  if (!talking || !$('consent').hidden) return ['repos', 0]
  if (r?.simulated) return ['parole', J.niveauVoixSimulee(t)]
  if (r && sound.currentTime < r.until) {
    const line = r.lines.findLast(l => l.at <= sound.currentTime)
    if (line) { caption(line.text); said(speaking, true); return ['parole', J.niveauVoix(loud())] }
  }
  return ['parole', J.niveauReflexion(t)] // réflexion : la même forme, presque calme
}

const caption = text => { if ($('spoken').textContent !== text) $('spoken').textContent = text }

// ears mesure la voix de l'IA juste avant les haut-parleurs.
let ears = null
function loud() {
  if (!ears) { ears = sound.createAnalyser(); ears.fftSize = 2048; ears.connect(sound.destination) }
  return ears
}

// consent montre l'action en attente et rend vrai si elle est autorisée. Un clic, jamais la voix :
// une parole mal comprise, ou celle d'une autre personne, ne doit rien lancer.
function consent(k, step) {
  $('wants').textContent = step.title
  $('risks').replaceChildren(...(step.warnings || []).map(w => el('p', '', '⚠ ' + w)))
  said('J\'attends votre accord'); caption(''); $('consent').hidden = false; $('deny').focus()
  return new Promise(ok => {
    const end = v => { $('consent').hidden = true; $('allow').onclick = $('deny').onclick = null; ok(v) }
    $('allow').onclick = () => end(true); $('deny').onclick = () => end(false)
    k.abort.signal.addEventListener('abort', () => end(undefined), {once: true})
  })
}
