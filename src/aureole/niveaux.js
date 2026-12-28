// Les réglages de volume d'origine : ils transforment le son en un « niveau » de 0 à 1 qui fait bouger l'auréole.
const volume = (analyseur, tampon) => {
  if (!analyseur) return 0;
  analyseur.getFloatTimeDomainData(tampon);
  let somme = 0;
  for (const v of tampon) somme += v * v;
  return Math.sqrt(somme / tampon.length);
};
const tamponMicro = new Float32Array(512), tamponVoix = new Float32Array(1024);

/** Micro : AnalyserNode avec fftSize = 1024. */
export const niveauMicro = (analyseur) => {
  const brut = Math.min(1, volume(analyseur, tamponMicro) * 7);
  return Math.min(1, Math.max(0, brut - 0.02) ** 0.7 * 1.25);
};
/** Voix de l'IA : AnalyserNode avec fftSize = 2048, placé juste avant les haut-parleurs. */
export const niveauVoix = (analyseur) => Math.min(1, volume(analyseur, tamponVoix) * 4.6);
/** Pendant que l'IA réfléchit : une respiration lente (t en secondes). */
export const niveauReflexion = (t) => 0.12 + 0.08 * Math.sin(t * 2.2);
/** Voix simulée, quand le vrai son ne peut pas être mesuré (voix du navigateur, par exemple). */
export const niveauVoixSimulee = (t) => Math.max(0, 0.35 + 0.3 * Math.sin(t * 9) * Math.sin(t * 3.1) + 0.2 * Math.sin(t * 5.3));
/** Écoute simulée, tirée de la démo de Jarvis 2. */
export const niveauEcouteSimulee = (t) => 0.3 + 0.2 * Math.sin(t * 7) * Math.sin(t * 2.3);
