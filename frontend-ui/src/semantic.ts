// Solo los componentes de Semantic UI que la interfaz usa, en el mismo orden
// del paquete completo. semantic.min.css trae 49 componentes (589 KB); estos
// 21 pesan cerca de la mitad.
//
// Al usar un componente nuevo de semantic-ui-react hay que agregar aquí su
// hoja de estilos (mismo nombre, en minúsculas). La prueba de navegador
// tests/navegador revisa que ninguna pantalla quede con componentes sin estilo.
import 'semantic-ui-css/components/reset.min.css';
import 'semantic-ui-css/components/site.min.css';
// Elementos
import 'semantic-ui-css/components/button.min.css';
import 'semantic-ui-css/components/container.min.css';
import 'semantic-ui-css/components/header.min.css';
import 'semantic-ui-css/components/icon.min.css';
import 'semantic-ui-css/components/input.min.css';
import 'semantic-ui-css/components/label.min.css';
import 'semantic-ui-css/components/loader.min.css';
import 'semantic-ui-css/components/segment.min.css';
// Colecciones
import 'semantic-ui-css/components/form.min.css';
import 'semantic-ui-css/components/menu.min.css';
import 'semantic-ui-css/components/message.min.css';
import 'semantic-ui-css/components/table.min.css';
// Vistas
import 'semantic-ui-css/components/feed.min.css';
// Módulos
import 'semantic-ui-css/components/checkbox.min.css';
import 'semantic-ui-css/components/dimmer.min.css';
import 'semantic-ui-css/components/dropdown.min.css';
import 'semantic-ui-css/components/modal.min.css';
import 'semantic-ui-css/components/popup.min.css';
import 'semantic-ui-css/components/transition.min.css';
