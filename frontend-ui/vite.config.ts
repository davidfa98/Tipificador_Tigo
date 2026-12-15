import { defineConfig, loadEnv, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';

// Ajusta las hojas de estilo de Semantic UI antes de empaquetarlas:
//
//  - Quita el @import de Google Fonts: la fuente Lato se sirve desde la propia
//    plataforma (src/fonts.css), sin pedirle nada a un tercero.
//  - Deja los íconos solo en woff2, que es lo que piden todos los navegadores
//    vigentes. Los formatos eot, ttf, svg y woff no se descargaban nunca, pero
//    sí se copiaban al sitio (2 MB).
function semanticUiLocal(): Plugin {
  return {
    name: 'semantic-ui-local',
    enforce: 'pre',
    transform(code, id) {
      if (!id.includes('semantic-ui-css')) return null;
      const out = code
        .replace(/@import url\([^)]*fonts\.googleapis\.com[^)]*\);?/g, '')
        .replace(/src:url\([^)]*\.eot\);/g, '')
        .replace(/url\([^)]*\.eot\?#iefix\) format\(['"]embedded-opentype['"]\),/g, '')
        .replace(/,url\([^)]*\.woff\) format\(['"]woff['"]\)/g, '')
        .replace(/,url\([^)]*\.ttf\) format\(['"]truetype['"]\)/g, '')
        .replace(/,url\([^)]*\.svg#[a-z-]*\) format\(['"]svg['"]\)/g, '');
      return out === code ? null : { code: out, map: null };
    },
  };
}

// En desarrollo, /api se reenvía al gateway para trabajar en el mismo origen
// (igual que en producción) y que la cookie de sesión funcione sin CORS.
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, '.', 'VITE_');
  const proxy = { '/api': { target: env.VITE_DEV_GATEWAY_URL || 'http://localhost:8081', changeOrigin: false } };
  return {
    plugins: [semanticUiLocal(), react()],
    server: { port: 5173, proxy },
    preview: { port: 4173, proxy },
    build: { outDir: 'dist', sourcemap: false, chunkSizeWarningLimit: 900 },
  };
});
