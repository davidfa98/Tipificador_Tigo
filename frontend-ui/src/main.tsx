import React from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import './fonts.css';
import './semantic';
import './theme.css';
import App from './App';
import { AuthProvider } from './auth/AuthContext';

// La plataforma no se muestra dentro de otra página: evita que un sitio ajeno
// la incruste en un marco invisible para hacerle dar clics al usuario
// (clickjacking). En el sitio estático no hay cómo enviar la cabecera
// X-Frame-Options, así que se comprueba aquí.
const framed = (() => {
  try {
    return window.top !== window.self;
  } catch {
    return true;
  }
})();

if (framed) {
  document.body.textContent = 'Abre la plataforma directamente en el navegador.';
} else {
  createRoot(document.getElementById('root')!).render(
    <React.StrictMode>
      <BrowserRouter>
        <AuthProvider>
          <App />
        </AuthProvider>
      </BrowserRouter>
    </React.StrictMode>,
  );
}
