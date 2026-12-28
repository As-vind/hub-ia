// L'auréole de Jarvis 2, extraite de son application (dist/app.js, version 0.5.0).
// Les calculs, couleurs, nombres et shaders sont ceux d'origine ; seuls les noms ont été rendus lisibles.
import {
  Scene,
  OrthographicCamera,
  Group,
  Color,
  WebGLRenderer,
  Vector2,
  BufferGeometry,
  Float32BufferAttribute,
  ShaderMaterial,
  LineSegments,
  Mesh,
  LineBasicMaterial,
  Points,
  PlaneGeometry,
  RingGeometry,
  MeshBasicMaterial,
  DoubleSide,
  AdditiveBlending,
} from 'three';
import { EffectComposer } from 'three/examples/jsm/postprocessing/EffectComposer.js';
import { RenderPass } from 'three/examples/jsm/postprocessing/RenderPass.js';
import { ShaderPass } from 'three/examples/jsm/postprocessing/ShaderPass.js';
import { UnrealBloomPass } from 'three/examples/jsm/postprocessing/UnrealBloomPass.js';
import { OutputPass } from 'three/examples/jsm/postprocessing/OutputPass.js';
var graine = 7,
  hasard = () => ((graine = (graine * 16807) % 2147483647), graine / 2147483647),
  LUMIERE = { transparent: !0, depthTest: !1, depthWrite: !1, blending: AdditiveBlending },
  FORME = `
  uniform float uT, uP, uEcoute, uParole, uNiveau, uElan;
  float onde(float a, float v) {
    // Écoute : deux grandes bosses, en haut à droite et en bas à gauche.
    float e = .62 * sin(a * 2. - .35 + .5 * sin(uP * .31 + v) + v * .5) + .38 * sin(a * 3. + 1.1 - uP * .42 + v * 1.7);
    // Parole : des lobes plus nombreux, qui tournent chacun à leur vitesse.
    float s = .30 * sin(a + uP * .29 + v * 2.1) + .40 * sin(a * 2. - uP * .37 + v * 2.3) + .34 * sin(a * 3. + uP * .52 + v * 4.1)
      + .13 * sin(a * 5. - uP * .83 + v * 1.3) + .05 * sin(a * 8. + uP * 1.2 + v * 3.7);
    return mix(e, s, uParole);
  }
  float rayon(float a, float l, float v) {
    // Les lignes sont serrées près de l'anneau et s'espacent vers le large : on les distingue une à une.
    float s = mix(l, l * l * (1.6 - .6 * l), uParole * .55);
    float n = onde(a + s * mix(.10, .55, uParole) * (v - .7), v);
    // Vers l'extérieur les bosses sont grandes, vers l'intérieur elles restent petites.
    float d = n * .62 + sqrt(n * n + .02) * .38 + .30 * uParole;
    float ampleur = uElan + mix(uNiveau * 1.02 * uEcoute, .36 + uNiveau * .80, uParole);
    // Pendant la parole, chaque voile a son propre bord intérieur : les bandes claires se croisent.
    float base = 1. + uParole * ((.095 + .11 * uNiveau) * (sin(a - uP * .45 + v * 2.2) * .85 + sin(a * 2. + uP * .33 + v * 3.9) * .32) - .05);
    // Tremblement : de petites dents qui courent sur le bord quand la voix monte.
    float dents = sin(a * 31. + uP * 5. + l * 5.) * sin(a * 7. - uP * 2.3 + v * 2.) + .6 * sin(a * 53. - uP * 7.);
    return base + s * d * ampleur + l * l * dents * .011 * uNiveau * (uParole + .5 * uEcoute)
      + .012 * uNiveau * sin(a * 11. + uP * 3. + v);
  }`,
  COULEUR = `
  uniform vec3 uTeinte;
  // Le passage à l'écoute traverse le blanc, puis le rose, avant l'or.
  vec3 couleurAnneau(float a, float l) {
    vec3 froid = mix(vec3(.62, .93, .97), uTeinte, .16 + .16 * sin(a + 2.));
    vec3 rose = vec3(1., .70, .54), or = mix(vec3(1., .66, .12), vec3(1., .54, .05), l);
    vec3 c = mix(mix(froid, vec3(.94, .95, .98), smoothstep(0., .22, uEcoute)), rose, smoothstep(.16, .5, uEcoute));
    c = mix(c, or, smoothstep(.45, .95, uEcoute));
    vec3 voile = mix(vec3(.98, .94, .80), mix(vec3(.52, .80, .86), uTeinte, .16), smoothstep(.05, .6, l));
    return mix(c, voile, uParole);
  }`,
  ANNEAU_V = `
  attribute float angle, ligne, voile;
  ${FORME}
  varying float vA, vL, vForce;
  void main() {
    // Une petite épaisseur permanente, pour que l'anneau au repos soit un ruban et non un trait.
    float r = rayon(angle, ligne, voile) + ((ligne * 29. + voile / 3.) / 30. - .5) * mix(mix(.054, .046, uEcoute), .10, uParole) * (1. - ligne * uParole);
    vA = angle; vL = ligne;
    vForce = .82 + .18 * sin(angle + .8 + uT * .15);
    gl_Position = projectionMatrix * modelViewMatrix * vec4(cos(angle) * r, sin(angle) * r, 0., 1.);
  }`,
  LIGNES_F = `
  uniform float uT, uEcoute, uParole, uNiveau, uElan, uDpr, uEchelle;
  ${COULEUR}
  varying float vA, vL, vForce;
  void main() {
    // Les traits font toujours un pixel : sur un écran fin ou grand, on les renforce.
    float densite = clamp(uDpr * uEchelle, .6, 2.4);
    float repos = mix(.13 * vForce, .11, uEcoute), ouvert = max(uParole, clamp((uNiveau * uEcoute + uElan) * 2., 0., 1.));
    // Près du cercle les lignes se superposent : chacune y est plus légère, sinon tout devient blanc.
    float alpha = mix(repos, mix(mix(.075, .09, uParole), mix(.34, .42, uParole), smoothstep(.12, .45, vL)), ouvert);
    gl_FragColor = vec4(couleurAnneau(vA, vL), alpha * densite);
  }`,
  VOILE_F = `
  uniform float uT, uEcoute, uParole, uNiveau, uElan;
  ${COULEUR}
  varying float vA, vL, vForce;
  void main() {
    float o = mix(.075 * clamp(uElan * 7. + uNiveau * 1.6, 0., 1.) * uEcoute + uElan * .5, .075, uParole);
    gl_FragColor = vec4(couleurAnneau(vA, vL * .8), o * smoothstep(0., .12, vL) * (1. - vL * .5));
  }`,
  BANDE_V = `
  attribute float angle, ligne, voile;
  ${FORME}
  varying float vL, vForce;
  void main() {
    float large = mix(.075, .115 + .06 * sin(angle * 2. + uP * .4 + voile * 2.6) + uNiveau * .05, uParole);
    float r = rayon(angle, 0., voile) + (ligne - .5) * large;
    vL = ligne; vForce = mix(1., .72 + .28 * sin(angle + uP * .3 + voile * 2.), uParole);
    gl_Position = projectionMatrix * modelViewMatrix * vec4(cos(angle) * r, sin(angle) * r, 0., 1.);
  }`,
  BANDE_F = `
  uniform float uEcoute, uParole, uNiveau; varying float vL, vForce;
  void main() {
    float o = pow(sin(vL * 3.14159), 1.4) * vForce;
    vec3 c = vec3(1., .74, .20) * uEcoute * (.16 + uNiveau * .22) + vec3(.86, .87, .74) * uParole * .30;
    gl_FragColor = vec4(c, o);
  }`,
  FANTOME_V = `
  attribute float angle, ligne;
  ${FORME}
  uniform float uFuite; varying float vO;
  void main() {
    float a = angle, l = ligne;
    float r = 1.02 + uFuite * .55 + .10 * (1. - uFuite * .4) * sin(a * 3. + 1.3 + l * .5) + .06 * sin(a * 5. - uFuite * 2. + l) + (l - .5) * .05;
    vO = (1. - uFuite) * smoothstep(0., .12, uFuite);
    gl_Position = projectionMatrix * modelViewMatrix * vec4(cos(a) * r, sin(a) * r, 0., 1.);
  }`,
  POINTS_V = `
  attribute float taille; attribute float phase; attribute vec3 teinte;
  uniform float uT, uDpr, uEchelle;
  varying vec3 vC; varying float vO;
  void main() {
    float a = uT * .02 * (phase - .5);
    vec3 p = position;
    p.xy = mat2(cos(a), -sin(a), sin(a), cos(a)) * p.xy;
    vC = teinte; vO = .55 + .45 * sin(uT * (.4 + phase) + phase * 40.);
    gl_Position = projectionMatrix * modelViewMatrix * vec4(p, 1.);
    gl_PointSize = max(1.2, taille * uDpr * uEchelle);
  }`,
  POINTS_F = `
  uniform float uOpacite; varying vec3 vC; varying float vO;
  void main() {
    float d = length(gl_PointCoord - .5) * 2.;
    float o = smoothstep(1., .25, d);
    gl_FragColor = vec4(vC, o * vO * uOpacite);
  }`,
  ETINCELLES_V = `
  attribute float angle, phase;
  ${FORME}
  uniform float uDpr, uEchelle; varying float vO, vAngle, vFin; varying vec3 vC;
  void main() {
    float vie = fract(uT * (.13 + phase * .20) + phase * 7.);
    float a = angle + vie * .16 + sin(phase * 50.) * .1;
    float loin = mix(.34 + phase * .30, .30 + phase * .62, uParole);
    float r = rayon(a, uParole * .55 + uEcoute * uNiveau * .6, 1.) + .01 + vie * loin * (.7 + uNiveau * .6);
    vO = sin(vie * 3.14159) * (.55 + .45 * sin(uT * 6. + phase * 90.));
    vAngle = a + (phase - .5) * 1.1; vFin = mix(.42, .20, uParole);
    vec3 or = mix(vec3(1., .62, .14), vec3(1., .86, .55), fract(phase * 13.));
    vC = mix(or, vec3(.80, .94, 1.), uParole);
    gl_Position = projectionMatrix * modelViewMatrix * vec4(cos(a) * r, sin(a) * r, 0., 1.);
    gl_PointSize = (3.5 + 8. * fract(phase * 31.) * fract(phase * 31.)) * uDpr * max(.5, uEchelle);
  }`,
  ETINCELLES_F = `
  uniform float uOpacite; varying float vO, vAngle, vFin; varying vec3 vC;
  void main() {
    vec2 p = (gl_PointCoord - .5) * 2.; p.y = -p.y;
    vec2 d = vec2(cos(vAngle), sin(vAngle));
    float loin = length(vec2(dot(p, d), dot(p, vec2(-d.y, d.x)) / vFin));
    gl_FragColor = vec4(vC, smoothstep(1., .35, loin) * vO * uOpacite);
  }`;
export class Aureole {
  rendu;
  scene = new Scene();
  camera = new OrthographicCamera(0, 1, 1, 0, -10, 10);
  composer;
  halo;
  groupe = new Group();
  sphere = new Group();
  cercles = [];
  fond;
  u = {
    uT: { value: 0 },
    uEcoute: { value: 0 },
    uParole: { value: 0 },
    uNiveau: { value: 0 },
    uP: { value: 0 },
    uElan: { value: 0 },
    uFuite: { value: 1 },
    uDpr: { value: 1 },
    uEchelle: { value: 1 },
    uTeinte: { value: new Color('#5fb4ff') },
  };
  opacites = { poussiere: { value: 1 }, fond: { value: 1 }, etincelles: { value: 0 }, lueur: { value: 0 } };
  cadre = { x: 0, y: 0, rayon: 100 };
  but = { x: 0, y: 0, rayon: 100 };
  elan = 0;
  ecouteBut = 0;
  paroleBut = 0;
  hauteur = 1;
  filaments;
  voile;
  bande;
  fantome;
  etincelles;
  niveau = 0;
  constructor(U) {
    ((this.rendu = new WebGLRenderer({ canvas: U, antialias: !0, powerPreference: 'high-performance' })),
      this.rendu.setClearColor(0, 1),
      (this.composer = new EffectComposer(this.rendu)),
      this.composer.addPass(new RenderPass(this.scene, this.camera)),
      (this.halo = new UnrealBloomPass(new Vector2(256, 256), 0.3, 0.35, 0.3)),
      this.composer.addPass(
        new ShaderPass({
          uniforms: { tDiffuse: { value: null } },
          vertexShader: 'varying vec2 v; void main(){ v = uv; gl_Position = vec4(position.xy, 0., 1.); }',
          fragmentShader:
            'uniform sampler2D tDiffuse; varying vec2 v; void main(){ vec3 c = texture2D(tDiffuse, v).rgb; float m = max(c.r, max(c.g, c.b)); gl_FragColor = vec4(c * (m > .7 ? (.7 + .5 * (1. - exp(-(m - .7) * 1.1))) / m : 1.), 1.); }',
        }),
      ),
      this.composer.addPass(this.halo),
      this.composer.addPass(new OutputPass()),
      this.scene.add(this.groupe),
      this.construireLueur(),
      this.construireSphere(),
      this.construireCercles(),
      this.construirePoussiere(),
      this.construireEtincelles(),
      this.construireAnneau());
  }
  construireAnneau() {
    let t = (a, o) => {
        let l = [],
          c = [],
          u = [],
          d = [];
        for (let m = 0; m < 3; m++)
          for (let M = 0; M < a; M++)
            for (let f = 0; f < 512; f++) {
              let h = (m * a + M) * 512,
                A = h + f,
                _ = h + ((f + 1) % 512);
              (l.push((f / 512) * Math.PI * 2),
                c.push(M / (a - 1)),
                u.push(m),
                o ? M && d.push(A, _, A - 512, _, _ - 512, A - 512) : d.push(A, _));
            }
        let g = new BufferGeometry();
        return (
          g.setAttribute('position', new Float32BufferAttribute(new Float32Array(l.length * 3), 3)),
          g.setAttribute('angle', new Float32BufferAttribute(l, 1)),
          g.setAttribute('ligne', new Float32BufferAttribute(c, 1)),
          g.setAttribute('voile', new Float32BufferAttribute(u, 1)),
          g.setIndex(d),
          g
        );
      },
      n = (a, o) => new ShaderMaterial({ ...LUMIERE, uniforms: this.u, vertexShader: a, fragmentShader: o, side: DoubleSide });
    this.voile = new Mesh(t(8, !0), n(ANNEAU_V, VOILE_F));
    let s = new LineSegments(t(30, !1), n(ANNEAU_V, LIGNES_F)),
      r = t(5, !1);
    ((this.fantome = new LineSegments(r, n(FANTOME_V, 'varying float vO; void main(){ gl_FragColor = vec4(.85, .26, .08, vO * .18); }'))),
      (this.bande = new Mesh(t(8, !0), n(BANDE_V, BANDE_F))));
    for (let a of [this.voile, s, this.bande, this.fantome]) ((a.frustumCulled = !1), this.groupe.add(a));
  }
  construireSphere() {
    let U = [],
      e = [],
      t = new Color('#d8f6ff'),
      n = new Color('#3f9fc9');
    for (let l = 0; l < 320; l++) {
      let c = (hasard() - 0.5) * Math.PI * 0.94,
        u = hasard() * Math.PI * 2,
        d = 0.5 + hasard() * 2.4,
        g = 1 + Math.floor(hasard() * 4),
        m = 0.03 + hasard() * 0.13,
        M = hasard() * 6.28,
        f = 0.43 * (0.72 + 0.28 * Math.sqrt(hasard())),
        h = n
          .clone()
          .lerp(t, hasard() * 0.8)
          .multiplyScalar(0.1 + hasard() * 0.34),
        A = null;
      for (let _ = 0; _ <= 44; _++) {
        let E = u + (_ / 44) * d,
          y = c + m * Math.sin(E * g + M) + 0.03 * Math.sin(E * 11 + M),
          b = [f * Math.cos(y) * Math.cos(E), f * Math.sin(y), f * Math.cos(y) * Math.sin(E)];
        (A && (U.push(...A, ...b), e.push(h.r, h.g, h.b, h.r, h.g, h.b)), (A = b));
      }
    }
    let s = new BufferGeometry();
    (s.setAttribute('position', new Float32BufferAttribute(U, 3)),
      s.setAttribute('color', new Float32BufferAttribute(e, 3)),
      (this.filaments = new LineBasicMaterial({ ...LUMIERE, vertexColors: !0 })),
      this.sphere.add(new LineSegments(s, this.filaments)),
      (this.sphere.rotation.x = 0.28),
      this.groupe.add(this.sphere));
    let r = [],
      a = [];
    for (let l = 0; l < 70; l++) {
      let c = hasard() * 6.283,
        u = 0.1 + hasard() * hasard() * 0.3;
      (r.push(0, 0, 0, Math.cos(c) * u * 1.25, Math.sin(c) * u, 0), a.push(0.6, 0.42, 0.25, 0, 0, 0));
    }
    let o = new BufferGeometry();
    (o.setAttribute('position', new Float32BufferAttribute(r, 3)),
      o.setAttribute('color', new Float32BufferAttribute(a, 3)),
      this.groupe.add(new LineSegments(o, new LineBasicMaterial({ ...LUMIERE, vertexColors: !0 }))));
  }
  disque(U, e, t = {}) {
    let n = new Mesh(
      new PlaneGeometry(U * 2, U * 2),
      new ShaderMaterial({
        ...LUMIERE,
        uniforms: { ...this.u, ...t },
        vertexShader:
          'varying vec2 v; void main(){ v = uv * 2. - 1.; gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.); }',
        fragmentShader: `uniform float uT, uParole, uEcoute, uNiveau; uniform vec3 uTeinte; varying vec2 v; ${e}`,
      }),
    );
    return (this.groupe.add(n), n);
  }
  construireLueur() {
    (this.disque(
      2.3,
      `void main(){ float d = length(v) * 2.3;
      float bord = exp(-pow(max(0., d - 1.12) / (.30 + uNiveau * .22), 1.3)) * smoothstep(2.3, 1.7, d);
      float dedans = smoothstep(.75, 1.35, d);
      vec3 c = mix(uTeinte, vec3(.06, .32, 1.), .7) * vec3(.25, .62, 1.) * uParole * (.13 + uNiveau * .10) + vec3(.62, .27, .02) * uEcoute * (.05 + uNiveau * .24);
      c *= bord * mix(.22, 1., dedans);
      c += vec3(.03, .12, .15) * uParole * smoothstep(1.15, .75, d); // l'intérieur se teinte de bleu-vert
      gl_FragColor = vec4(c, 1.); }`,
    ),
      this.disque(
        0.62,
        `void main(){ vec2 q = v * .62; q.x *= mix(1., .86, uParole); float d = length(q);
      float b = 1. + .06 * sin(uT * 2.1);
      float point = smoothstep(.085 * b, .035 * b, d) + .55 * exp(-d * d / .006);
      float large = exp(-d * d / (.026 + uNiveau * .012));
      float eclat = exp(-d * d / (.008 + uNiveau * .040)) * (.2 + uNiveau * .9);
      vec3 c = vec3(1., .90, .74) * point * (1. - uParole) + vec3(1., .60, .46) * large * uParole * (.66 + uNiveau * .22) + vec3(1., .95, .84) * eclat * uEcoute
        + vec3(.55, .36, .10) * exp(-d * d / .035) * (1. - uParole) * .55;
      gl_FragColor = vec4(c, 1.); }`,
      ));
  }
  arc(U, e, t, n, s, r) {
    return new Mesh(
      new RingGeometry(U - n / 2, U + n / 2, Math.max(8, Math.ceil((t - e) * 60)), 1, e, t - e),
      new MeshBasicMaterial({ ...LUMIERE, color: s, opacity: r, side: DoubleSide }),
    );
  }
  graduations(U, e, t, n, s, r = 0) {
    let a = [];
    for (let l = 0; l < t; l++) {
      if (r && l % r === 0) continue;
      let c = (l / t) * Math.PI * 2;
      a.push(Math.cos(c) * U, Math.sin(c) * U, 0, Math.cos(c) * e, Math.sin(c) * e, 0);
    }
    let o = new BufferGeometry();
    return (
      o.setAttribute('position', new Float32BufferAttribute(a, 3)),
      new LineSegments(o, new LineBasicMaterial({ ...LUMIERE, color: n, opacity: s }))
    );
  }
  construireCercles() {
    let U = Math.PI * 2,
      e = Math.PI / 180,
      t = (r, ...a) => {
        let o = new Group();
        (o.add(...a), (o.userData.vitesse = r), this.cercles.push(o), this.groupe.add(o));
      };
    (t(
      0.05,
      this.graduations(0.5, 0.525, 120, '#9fe3ff', 0.75, 10),
      this.arc(0.495, 0, U, 0.004, '#8fdcff', 0.7),
      this.arc(0.535, 0, U, 0.004, '#8fdcff', 0.5),
    ),
      t(
        -0.03,
        this.arc(0.455, 0.4, 2.6, 0.006, '#9fe3ff', 0.6),
        this.arc(0.455, 3.4, 5.7, 0.006, '#9fe3ff', 0.6),
        this.graduations(0.465, 0.478, 180, '#6fc6ee', 0.45),
      ),
      t(0, this.arc(0.632, 0, U, 0.007, '#d6f1ff', 0.75), this.arc(0.715, 0, U, 0.004, '#9ccfe8', 0.55)));
    let n = (r, a) => [
      this.arc(0.674, r, r + a, 0.05, '#4aa8d0', 0.24),
      this.arc(0.65, r, r + a, 0.004, '#bfeaff', 0.8),
      this.arc(0.698, r, r + a, 0.004, '#bfeaff', 0.8),
    ];
    (t(0, ...n(-101 * e, 32 * e), ...n(143 * e, 20 * e), ...n(168 * e, 10 * e)),
      t(0.012, this.graduations(0.632, 0.655, 24, '#d6f1ff', 0.5)),
      t(-0.008, this.graduations(1.215, 1.222, 150, '#7fa9bd', 0.55)));
    let s = (r, a, o, l, c) => {
      let u = new Mesh(new PlaneGeometry(o - a, l), new MeshBasicMaterial({ ...LUMIERE, color: c }));
      return (u.position.set((Math.cos(r) * (a + o)) / 2, (Math.sin(r) * (a + o)) / 2, 0), (u.rotation.z = r), u);
    };
    t(
      0,
      s(94 * e, 0.6, 0.79, 0.014, '#e8b23c'),
      s(94 * e, 1.13, 1.22, 0.014, '#f0c050'),
      s(-41 * e, 0.655, 0.745, 0.08, '#e0a020'),
      this.arc(1.13, 146 * e, 161 * e, 0.012, '#c4481c', 0.95),
      this.arc(1.13, 167 * e, 175 * e, 0.02, '#c4481c', 0.95),
      this.arc(1.13, -49 * e, -41 * e, 0.014, '#e8b23c', 0.95),
    );
  }
  points(U, e, t, n) {
    let s = [],
      r = [],
      a = [],
      o = [];
    for (let u = 0; u < U; u++) {
      let d = e();
      (s.push(d.p[0], d.p[1], 0), r.push(d.taille), a.push(hasard()), o.push(d.c.r, d.c.g, d.c.b));
    }
    let l = new BufferGeometry();
    (l.setAttribute('position', new Float32BufferAttribute(s, 3)),
      l.setAttribute('taille', new Float32BufferAttribute(r, 1)),
      l.setAttribute('phase', new Float32BufferAttribute(a, 1)),
      l.setAttribute('teinte', new Float32BufferAttribute(o, 3)));
    let c = new Points(
      l,
      new ShaderMaterial({
        ...LUMIERE,
        uniforms: { ...this.u, uEchelle: n, uOpacite: t },
        vertexShader: POINTS_V,
        fragmentShader: POINTS_F,
      }),
    );
    return ((c.frustumCulled = !1), c);
  }
  construirePoussiere() {
    let U = new Color('#e4f6ff'),
      e = new Color('#5aa9d8'),
      t = (s) => {
        let r = hasard() * 6.283;
        return [Math.cos(r) * s, Math.sin(r) * s];
      };
    this.groupe.add(
      this.points(
        2600,
        () => ({
          p: t(hasard() < 0.8 ? 0.56 + 0.41 * Math.sqrt(hasard()) : 1 + 0.3 * hasard() * hasard()),
          taille: 1.4 + hasard() * 2.6,
          c: e.clone().lerp(U, hasard()).multiplyScalar(1),
        }),
        this.opacites.poussiere,
        this.u.uEchelle,
      ),
    );
    let n = new Color('#2f6fae');
    ((this.fond = this.points(
      190,
      () => ({
        p: [hasard() * 2 - 1, hasard() * 2 - 1],
        taille: hasard() < 0.72 ? 1.5 + hasard() * 2 : 6 + hasard() * 9,
        c: n
          .clone()
          .lerp(e, hasard())
          .multiplyScalar(0.25 + hasard() * 0.4),
      }),
      this.opacites.fond,
      { value: 1 },
    )),
      (this.fond.renderOrder = -1),
      this.scene.add(this.fond));
  }
  construireEtincelles() {
    let e = [],
      t = [];
    for (let s = 0; s < 620; s++) (e.push(hasard() * 6.283), t.push(hasard()));
    let n = new BufferGeometry();
    (n.setAttribute('position', new Float32BufferAttribute(new Float32Array(620 * 3), 3)),
      n.setAttribute('angle', new Float32BufferAttribute(e, 1)),
      n.setAttribute('phase', new Float32BufferAttribute(t, 1)),
      (this.etincelles = new Points(
        n,
        new ShaderMaterial({
          ...LUMIERE,
          uniforms: { ...this.u, uOpacite: this.opacites.etincelles },
          vertexShader: ETINCELLES_V,
          fragmentShader: ETINCELLES_F,
        }),
      )),
      (this.etincelles.frustumCulled = !1),
      this.groupe.add(this.etincelles));
  }
  definirEtat(U) {
    (this.paroleBut && U !== 'parole' && (this.u.uFuite.value = 0),
      U === 'ecoute' && !this.ecouteBut && (this.elan = 1),
      (this.ecouteBut = U === 'ecoute' ? 1 : 0),
      (this.paroleBut = U === 'parole' ? 1 : 0));
  }
  definirCouleur(U) {
    this.u.uTeinte.value.set(U);
  }
  definirParticules(U) {
    ((this.opacites.fond.value = U ? 1 : 0), (this.opacites.poussiere.value = U ? 1 : 0.35));
  }
  viser(U) {
    this.but = U;
  }
  taille(U, e, t) {
    ((this.hauteur = e),
      this.rendu.setPixelRatio(t),
      this.rendu.setSize(U, e, !1),
      this.composer.setPixelRatio(t),
      this.composer.setSize(U, e),
      (this.u.uDpr.value = t),
      (this.camera.right = U),
      (this.camera.top = e),
      this.camera.updateProjectionMatrix(),
      this.fond.position.set(U / 2, e / 2, 0),
      this.fond.scale.set(U * 0.55, e * 0.55, 1));
  }
  image(U, e, t = !1) {
    let n = (u) => (t ? 1 : 1 - Math.exp(-e * u));
    ((this.u.uT.value = U),
      (this.u.uEcoute.value += (this.ecouteBut - this.u.uEcoute.value) * n(5)),
      (this.u.uParole.value += (this.paroleBut - this.u.uParole.value) * n(4)));
    let s = this.u.uNiveau;
    ((s.value += (this.niveau - s.value) * n(this.niveau > s.value ? 26 : 7.5)),
      (this.u.uP.value = t ? U * 1.7 : this.u.uP.value + e * (0.55 + this.u.uParole.value * 0.7 + s.value * 3.4)),
      (this.elan = t ? 0 : this.elan * Math.exp(-e * 2.6)),
      (this.u.uElan.value = 0.55 * this.elan * (1 - this.elan) * 2),
      (this.u.uFuite.value = t ? 1 : Math.min(1, this.u.uFuite.value + e / 1.1)),
      (this.fantome.visible = this.u.uFuite.value < 1));
    let r = this.u.uEcoute.value + this.u.uParole.value;
    ((this.voile.visible = this.bande.visible = this.etincelles.visible = r > 0.01),
      (this.opacites.etincelles.value = Math.min(1, r) * (0.75 + s.value * 0.5)));
    for (let u of ['x', 'y', 'rayon']) this.cadre[u] += (this.but[u] - this.cadre[u]) * n(5.5);
    let { x: a, y: o, rayon: l } = this.cadre;
    (this.groupe.position.set(a, this.hauteur - o, 0),
      this.groupe.scale.set(l, l, 1),
      (this.u.uEchelle.value = l / 260),
      (this.sphere.rotation.y = U * 0.16),
      this.filaments.color.setScalar(
        1.45 * this.u.uDpr.value * Math.min(1.3, this.u.uEchelle.value) * (1 + this.u.uParole.value * 0.6 + r * s.value * 0.6),
      ),
      (this.halo.strength = 0.24 - 0.11 * this.u.uParole.value - 0.02 * this.u.uEcoute.value));
    let c = s.value * Math.min(1, r);
    this.sphere.scale.set(1 + 0.16 * c + 0.24 * this.u.uParole.value, 1 - 0.08 * c + 0.1 * this.u.uParole.value, 1);
    for (let u of this.cercles) u.rotation.z = U * u.userData.vitesse;
    this.composer.render();
  }
}
