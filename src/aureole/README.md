# L'auréole de la conversation à voix haute

Reprise de Jarvis 2. `internal/gateway/ui/aureole.min.js` en est la version prête à servir, avec
three.js r188 (licence MIT) dedans. Pour la refaire depuis ce dossier :

    npm i --no-save three@0.188.0 esbuild
    npx esbuild index.js --bundle --minify --format=iife --global-name=AureoleJarvis --outfile=../internal/gateway/ui/aureole.min.js

Elle dessine de la lumière sur un fond noir et demande WebGL 2. `internal/gateway/ui/voice.js` s'en sert.
