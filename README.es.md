<div align="center">

# DroidMCP

**Servidores Model Context Protocol nativos para Android y Termux**

Binarios Go autocontenidos que le dan a cualquier cliente MCP — Claude Code, Gemini CLI o el tuyo propio —
manos sobre un dispositivo Android. Sin Node.js, sin Python, sin runtime que instalar.

[![CI](https://img.shields.io/github/actions/workflow/status/kahz12/DroidMCP/build.yml?branch=main&style=flat-square&label=CI)](https://github.com/kahz12/DroidMCP/actions/workflows/build.yml)
[![Release](https://img.shields.io/github/v/release/kahz12/DroidMCP?style=flat-square)](https://github.com/kahz12/DroidMCP/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![Platform](https://img.shields.io/badge/Android%20%C2%B7%20Termux-ARM64-3DDC84?style=flat-square&logo=android&logoColor=white)](https://termux.dev)
[![License](https://img.shields.io/badge/license-MIT-blue?style=flat-square)](LICENSE)

[English](README.md) · [Español](README.es.md) · [Guía de uso](docs/usage.es.md) · [Seguridad](docs/security.md) · [Roadmap](ROADMAP.md)

</div>

---

## De un vistazo

| Cero dependencias | Seguro por defecto | Catorce servidores enfocados |
|:---|:---|:---|
| Un binario ARM64 autocontenido por servidor, Go puro — sin CGO, sin intérprete, nada más que instalar. | Listener solo en loopback, autenticación por API key, TLS opcional, raíces en sandbox, logs redactados, releases firmadas. | Archivos, GitHub, web scraping, shell, LAN, portapapeles, medios, SQLite, sensores del dispositivo, notificaciones, contactos, SMS, LLMs en el dispositivo y tareas programadas — cada uno tras una superficie de tools pequeña y auditable. |

```
   Claude Code · Gemini CLI · cualquier cliente MCP
                          │
                          │  MCP sobre Streamable HTTP · SSE · stdio
                          ▼
       ┌──────────────────────────────────────┐
       │      DroidMCP — Termux · ARM64       │
       ├────────────┬────────────┬────────────┤
       │ filesystem │   github   │  scraper   │
       ├────────────┼────────────┼────────────┤
       │   termux   │  network   │ clipboard  │
       ├────────────┼────────────┼────────────┤
       │   media    │   sqlite   │  sensors   │
       ├────────────┴────────────┴────────────┤
       │            notifications             │
       ├────────────┬────────────┬────────────┤
       │  contacts  │    sms     │ llm-proxy  │
       ├────────────┴──────┬─────┴────────────┤
       │     automation    │     calendar     │
       └───────────────────┴──────────────────┘
```

## En funcionamiento

Capturas de un teléfono con Android 15 en Termux, solo recortadas: los binarios
android/arm64 de la release v0.4.1 respondiendo a un cliente MCP por Streamable
HTTP. A la izquierda, llamadas a tools de seis servidores. A la derecha, lo que
rechazan: configuraciones inseguras al arrancar y, en cada llamada, una key
incorrecta, path traversal, un comando fuera de la allowlist, `LD_PRELOAD`,
SSRF a loopback, `ATTACH` en SQL y un permiso que Termux:API no tiene.

<p align="center">
  <img src="docs/images/demo-tools.png" width="400" align="top" alt="Termux en Android: siete servidores DroidMCP responden ok a su health check y luego un cliente MCP llama a get_battery, run_command (uname), extract_metadata sobre example.com, escribe y lee un archivo, consulta SQLite y convierte una imagen con ffmpeg, todo con éxito">
  <img src="docs/images/demo-security.png" width="400" align="top" alt="Termux en Android: mcp-sms sin key, mcp-termux sin allowlist y mcp-filesystem con DROIDMCP_ROOT=/ se niegan a arrancar; una API key incorrecta, path traversal, un comando no permitido, LD_PRELOAD, una petición a loopback, ATTACH en SQL y list_sms sin el permiso READ_SMS se rechazan con un error claro">
</p>

## Servidores

| Servidor | Puerto por defecto | Enfoque | Requiere |
|----------|:---:|---------|----------|
| `mcp-filesystem` | `3000` | Operaciones de archivos en sandbox, con protección contra path traversal | `DROIDMCP_ROOT` + key |
| `mcp-github` | `3001` | API completa de GitHub vía Personal Access Token | `GITHUB_TOKEN` + key |
| `mcp-scraper` | `3002` | Web scraping y extracción sin Chromium | — |
| `mcp-termux` | `3003` | Ejecución de shell y gestión de paquetes | allowlist + key |
| `mcp-network` | `3004` | Descubrimiento de LAN y escaneo de puertos | — |
| `mcp-clipboard` | `3005` | Puente del portapapeles de Android vía Termux:API | `termux-api` |
| `mcp-media` | `3006` | Navegación de medios y transformaciones con `ffmpeg` | `DROIDMCP_ROOT` + key |
| `mcp-sqlite` | `3007` | Bases de datos SQLite locales, Go puro — sin CGO | `DROIDMCP_ROOT` + key |
| `mcp-sensors` | `3008` | Sensores del dispositivo: batería, ubicación, WiFi, brillo, volumen | `termux-api` |
| `mcp-notifications` | `3009` | Notificaciones de Android y estado de No molestar | `termux-api` |
| `mcp-contacts` | `3010` | Agenda de solo lectura: búsqueda, exportación (JSON/vCard) | `termux-api` |
| `mcp-sms` | `3011` | Leer SMS (OTP/2FA) y enviar mensajes reales | `termux-api` + key |
| `mcp-llm-proxy` | `3012` | LLMs en el dispositivo a través de un Ollama local | `ollama` |
| `mcp-automation` | `3013` | Scripts de shell programados (cron o intervalo) bajo una allowlist obligatoria | allowlist + key |
| `mcp-calendar` | `3014` | Eventos de calendario en una cuenta CalDAV (Nextcloud, iCloud, Fastmail…) | cuenta CalDAV + key |

Despliega un servidor para ver su lista de tools; la referencia completa por
tool, con argumentos y ejemplos, está en la [guía de uso](docs/usage.es.md).

<details>
<summary><b>mcp-filesystem</b> — operaciones de archivos seguras dentro de una raíz configurable</summary>
<br>

| Tool | Descripción |
|------|-------------|
| `read_file` | Lee el contenido de un archivo |
| `read_file_lines` | Lee un rango de líneas de un archivo |
| `write_file` | Escribe o crea un archivo (crea directorios padre) |
| `list_directory` | Lista el contenido de un directorio con tipo y tamaño |
| `stat` | Metadatos de archivo: tamaño, modo, fechas, propietario |
| `search_files` | Búsqueda recursiva de archivos con patrones glob |
| `delete_file` | Elimina un archivo o directorio vacío (nunca la raíz misma) |
| `move_file` | Mueve o renombra un archivo/directorio (crea los directorios padre) |
| `copy_file` | Copia un archivo |

</details>

<details>
<summary><b>mcp-github</b> — operaciones completas de GitHub, sobre <code>google/go-github</code></summary>
<br>

| Tool | Descripción |
|------|-------------|
| `list_repos` · `get_repo` · `fork_repo` | Navega y haz fork de repositorios |
| `list_branches` · `list_tags` · `list_releases` | Lista refs y releases del repositorio |
| `list_commits` · `get_commit` | Navega el historial de commits y sus detalles |
| `create_issue` · `list_issues` | Abre y lista issues (filtrable por estado) |
| `comment_issue` · `close_issue` · `label_issue` | Gestiona issues existentes |
| `get_file` · `commit_file` | Lee y escribe archivos del repositorio vía la Content API |
| `get_pr` · `create_pr` · `review_pr` · `merge_pr` | Ciclo completo de pull requests |
| `search_code` · `search_issues` | Busca código e issues en todo GitHub |

</details>

<details>
<summary><b>mcp-scraper</b> — scraping ligero sobre <code>net/http</code> + <code>goquery</code>, sin Chromium</summary>
<br>

| Tool | Descripción |
|------|-------------|
| `fetch_page` | Descarga el HTML crudo de una URL |
| `extract_text` | Extrae texto limpio (elimina scripts, estilos, ruido) |
| `extract_links` | Extrae todas las URLs absolutas de una página |
| `extract_table` | Extrae tablas HTML como JSON estructurado |
| `extract_metadata` | Extrae título, descripción, canonical, `og:*`, `twitter:*` |
| `search_in_page` | Busca texto o regex en el texto visible, con contexto |

</details>

<details>
<summary><b>mcp-termux</b> — interacción directa con el entorno Termux</summary>
<br>

| Tool | Descripción |
|------|-------------|
| `run_command` | Ejecuta un programa de la allowlist obligatoria |
| `install_pkg` · `list_pkgs` | Gestión de paquetes vía `pkg` |
| `read_env` | Lee una o todas las variables de entorno (credenciales redactadas) |
| `get_storage` | Uso de almacenamiento del home, el prefix y el compartido |
| `termux_battery_status` · `termux_location` | Estado del dispositivo vía Termux:API |
| `termux_notification` · `termux_toast` | Muestra notificaciones y toasts |
| `termux_sms_send` · `termux_tts_speak` | Envía SMS y lee texto en voz alta vía TTS |

</details>

<details>
<summary><b>mcp-network</b> — descubrimiento de LAN mediante sondas TCP concurrentes</summary>
<br>

Android 11+ oculta las interfaces de red a las apps, así que ahí la subred a
escanear es la `/24` alrededor de la IP del Wi-Fi (leída con `termux-api`) y
`network_info` informa poco más que los servidores DNS.

| Tool | Descripción |
|------|-------------|
| `scan_network` | Escanea una subred en busca de hosts activos (autodetecta la subred) |
| `check_ports` | Escanea puertos comunes en un host específico |
| `nslookup` · `reverse_dns` | Resolución DNS directa e inversa |
| `traceroute` | Traza la ruta hasta un host (sin root, vía `tracepath`) |
| `network_info` | Gateway, servidores DNS, interfaces, subred detectada |
| `list_devices` · `get_device_info` | Inventario persistente de dispositivos de escaneos anteriores |

</details>

<details>
<summary><b>mcp-clipboard</b> — puente del portapapeles de Android (requiere Termux:API)</summary>
<br>

Requiere el paquete `termux-api` y la app Android
[Termux:API](https://wiki.termux.com/wiki/Termux:API); sin ellos, las tools
fallan con un mensaje que indica qué paso falta.

| Tool | Descripción |
|------|-------------|
| `get_clipboard` | Lee el contenido actual del portapapeles (binario vía base64); desde Android 10 solo funciona con Termux en primer plano |
| `set_clipboard` | Escribe texto o bytes codificados en base64 al portapapeles |
| `clear_clipboard` | Restablece el portapapeles a un valor vacío |
| `clipboard_history` | Historial en memoria (expulsión FIFO, acotado por variables) |

</details>

<details>
<summary><b>mcp-media</b> — navegación y transformación de medios dentro de una raíz configurable</summary>
<br>

El listado y las dimensiones de imagen son Go puro; la conversión, las miniaturas
y la extracción de audio usan `ffmpeg`, y `get_metadata` se enriquece con
`exiftool` cuando está instalado.

| Tool | Descripción |
|------|-------------|
| `list_media` | Lista archivos de imagen/vídeo/audio (recursivo, filtrable por tipo) |
| `get_metadata` | Tamaño, dimensiones de imagen y EXIF/metadatos de un archivo |
| `convert_image` | Convierte el formato de una imagen y/o la redimensiona |
| `thumbnail` | Genera una miniatura desde una imagen o un frame de vídeo |
| `extract_audio` | Extrae la pista de audio de un vídeo |

</details>

<details>
<summary><b>mcp-sqlite</b> — bases de datos SQLite locales, Go puro (sin CGO)</summary>
<br>

Basado en `modernc.org/sqlite`; las bases de datos son archivos bajo
`DROIDMCP_ROOT`, y todos los valores se enlazan como parámetros — los marcadores
`?` mantienen las sentencias a salvo de inyección.

| Tool | Descripción |
|------|-------------|
| `open_db` | Abre una base de datos, creando el archivo (y directorios padre) si falta |
| `query` | Ejecuta una sentencia de lectura (SELECT/WITH/PRAGMA/…) y devuelve filas en JSON |
| `execute` | Ejecuta una sentencia de escritura (INSERT/UPDATE/DELETE/DDL); devuelve filas afectadas |
| `list_tables` | Lista tablas y vistas de usuario (excluye los objetos internos `sqlite_*`) |
| `describe_table` | Esquema de columnas de una tabla (nombre, tipo, NOT NULL, default, PK) |
| `export_csv` | Vuelca el resultado de una consulta a un archivo CSV bajo la raíz |

</details>

<details>
<summary><b>mcp-sensors</b> — sensores y estado del dispositivo, solo lectura (requiere Termux:API)</summary>
<br>

Requiere el paquete `termux-api` y la app Android Termux:API. Todas las tools son
de solo lectura; los resultados pasan el JSON de la API tal cual, salvo los
informes de error de Termux:API (un permiso que falta, ninguna ubicación), que
vuelven como errores que dicen qué conceder.
`get_brightness` lee el proveedor de ajustes de Android (Termux:API no tiene
getter de brillo) y puede no estar disponible en algunos dispositivos.

| Tool | Descripción |
|------|-------------|
| `get_battery` | Nivel de batería, estado de carga, salud, temperatura |
| `get_location` | Ubicación GPS/network/passive; `last` devuelve el último fix cacheado |
| `get_wifi_info` | Conexión WiFi actual: SSID, IP, velocidad de enlace, RSSI |
| `get_brightness` | Nivel de brillo de pantalla y modo auto-brillo |
| `get_volume` | Volumen de todos los streams de audio |
| `list_sensors` | Disponibilidad de las tools más el inventario de sensores hardware |

</details>

<details>
<summary><b>mcp-notifications</b> — notificaciones de Android y No molestar (requiere Termux:API)</summary>
<br>

Requiere el paquete `termux-api` y la app Android Termux:API. `send` y `dismiss`
tienen efectos visibles pero no tocan archivos; se recomienda ejecutar con key.
`list_notifications` necesita el permiso de Acceso a Notificaciones concedido a
Termux:API; sin él la llamada puede agotar el tiempo con un error que lo indica.
Si Android lo rechaza como ajuste restringido (Termux:API instalado desde un
APK), permite antes los ajustes restringidos desde el menú ⋮ de su información
de app. `get_dnd_status` lee el proveedor de ajustes de Android (Termux:API
no tiene getter de No molestar) y puede no estar disponible en algunos
dispositivos.

| Tool | Descripción |
|------|-------------|
| `send_notification` | Publica una notificación con contenido, y opcional título, id, prioridad |
| `list_notifications` | Lista las notificaciones activas como JSON |
| `dismiss_notification` | Descarta una notificación por id |
| `get_dnd_status` | Estado de No molestar leído de `global zen_mode` |

</details>

<details>
<summary><b>mcp-contacts</b> — agenda de Android de solo lectura (requiere Termux:API)</summary>
<br>

Requiere el paquete `termux-api` y la app Android Termux:API, con el permiso de
Contactos concedido. De solo lectura, así que se permite modo dev sin key en
localhost; se recomienda una key porque la agenda es información personal. El
comando de backend no toma argumentos — cada filtro se aplica en memoria, así que
nada de lo que escriba quien llama llega a una línea de comandos. `list_groups`
es un stub documentado (Termux:API no tiene endpoint de grupos).

| Tool | Descripción |
|------|-------------|
| `search_contacts` | Filtra por nombre o número (subcadena, insensible al formato) |
| `get_contact` | Registros completos para un nombre y/o número exacto |
| `list_groups` | Stub: los grupos no están disponibles vía Termux:API |
| `export_contacts` | Exporta (opcionalmente filtrado) como JSON o vCard 3.0 |

</details>

<details>
<summary><b>mcp-sms</b> — leer y enviar SMS de Android (requiere Termux:API, sin modo dev)</summary>
<br>

Requiere el paquete `termux-api` y la app Android Termux:API con permisos de SMS.
El servidor de mayor privilegio de Termux:API: leer mensajes expone códigos
OTP/2FA y `send_sms` envía un mensaje **real, facturable e irreversible** — así
que **se niega a arrancar sin key** (`DROIDMCP_SMS_KEY` o `DROIDMCP_API_KEY`).
`send_sms` valida los destinatarios como números de teléfono y pasa el cuerpo por
stdin, así que el contenido del mensaje nunca llega a un shell, y está limitado a
10 mensajes por hora salvo que `DROIDMCP_SMS_RATE_LIMITS` diga otra cosa.

| Tool | Descripción |
|------|-------------|
| `list_sms` | Lista mensajes almacenados por buzón (inbox/sent/…) con paginación |
| `search_sms` | Filtro en memoria por texto del cuerpo y/o número de contacto |
| `send_sms` | Envía un SMS real a uno o más destinatarios |

</details>

<details>
<summary><b>mcp-llm-proxy</b> — modelos locales vía Ollama, sin salir a la nube</summary>
<br>

Requiere un demonio Ollama en marcha (`pkg install ollama` o un equipo en la
misma LAN). La dirección viene de `DROIDMCP_OLLAMA_HOST` y **nunca** de un
argumento de tool, así que el modelo que llama no puede redirigir los prompts;
por defecto es `http://127.0.0.1:11434`. Un host fuera del dispositivo o de la
LAN se rechaza salvo que se ponga `DROIDMCP_LLMPROXY_ALLOW_REMOTE=1`, lo que
evita que los prompts salgan de la red sin querer; la misma regla se recomprueba
sobre la IP a la que se conecta y no se sigue ningún redirect. Las respuestas se
devuelven enteras (sin streaming) y la generación en el dispositivo es lenta, de
ahí que el timeout por defecto de `generate` sea de 300s. Se permite modo dev; la
key por servidor es `DROIDMCP_LLMPROXY_KEY` (sin separador, como el binario).

| Tool | Descripción |
|------|-------------|
| `list_models` | Modelos instalados con tamaño, familia y cuantización |
| `generate` | Completado de una sola pasada con system prompt y sampling opcionales |
| `embed` | Vector de embedding para un texto |
| `model_info` | Familia, tamaño de parámetros, ventana de contexto y capacidades |

</details>

<details>
<summary><b>mcp-automation</b> — scripts programados que ejecuta el propio servidor</summary>
<br>

Ejecuta scripts de shell según una expresión cron o un intervalo mientras el
servidor está en marcha (mantenlo con `tmux` o Termux:Boot más
`termux-wake-lock`). No tiene modo dev ni un "permitir todo" por defecto: se
niega a arrancar sin key y sin `DROIDMCP_AUTOMATION_ALLOWLIST`. Los scripts se
ejecutan en un intérprete de shell embebido que comprueba cada comando externo
contra esa lista al arrancarlo — también dentro de tuberías, `$(…)` y `eval` —,
resolviendo los nombres con el `PATH` del servidor. Los scripts no pueden
escribir archivos con `>` ni cambiar `LD_*`/`DYLD_*`, y cada ejecución tiene un
timeout y la salida limitada. Cron usa `DROIDMCP_AUTOMATION_TZ`, `TZ` o la zona
horaria del propio Android.

| Tool | Descripción |
|------|-------------|
| `create_task` | Programa un script con `cron` o `interval_seconds` |
| `list_tasks` | Tareas con horario, próxima ejecución y último resultado |
| `run_task` | Ejecuta una tarea ahora y devuelve su salida |
| `delete_task` | Borra una tarea y la detiene si está en marcha |
| `task_history` | Las 20 ejecuciones más recientes de una tarea con su salida |

</details>

<details>
<summary><b>mcp-calendar</b> — eventos de tu calendario CalDAV, sincronizado con el móvil</summary>
<br>

Termux:API no tiene comandos de calendario, así que este servidor habla CalDAV
con la cuenta con la que sincroniza el calendario del móvil (Nextcloud, Radicale,
Baïkal, iCloud, Fastmail…, mediante DAVx⁵ o la app del proveedor): un evento
creado aquí aparece en el móvil en la siguiente sincronización. La dirección
sale de `DROIDMCP_CALDAV_URL` y las credenciales (una contraseña de aplicación)
de `DROIDMCP_CALDAV_USERNAME` y `DROIDMCP_CALDAV_PASSWORD`, nunca de los
argumentos de las tools; se rechaza `http` sin cifrar fuera de la red local y no
se siguen redirecciones a otro host. Los eventos recurrentes se expanden en el
dispositivo, con sus excepciones, así que el resultado no depende del servidor.
Las horas se muestran en `DROIDMCP_CALENDAR_TZ`, `TZ` o la zona horaria de
Android. Sin modo dev: guarda la contraseña de la cuenta, así que no arranca sin
key. Google Calendar no está soportado (su CalDAV exige OAuth).

| Tool | Descripción |
|------|-------------|
| `list_calendars` | Los calendarios de la cuenta, cuáles son de solo lectura y el predeterminado |
| `list_events` | Eventos de un rango, con los recurrentes expandidos y filtro de texto opcional |
| `create_event` | Evento con hora o de día completo, sin sobrescribir nunca uno existente |
| `update_event` | Cambia título, horas, notas o lugar; se niega si otro cliente lo cambió entretanto |
| `delete_event` | Borra un evento (o serie) y lo vuelve a leer para confirmarlo |
| `check_availability` | Bloques ocupados y huecos libres, opcionalmente dentro del horario laboral |

</details>

## Inicio rápido

**Desde una release** — cada release incluye un binario por servidor más un
`SHA256SUMS` firmado ([detalles de verificación](docs/security.md#verifying-a-release)):

```bash
curl -LO https://github.com/kahz12/DroidMCP/releases/latest/download/droidmcp-filesystem
curl -LO https://github.com/kahz12/DroidMCP/releases/latest/download/SHA256SUMS
sha256sum -c SHA256SUMS --ignore-missing
chmod +x droidmcp-filesystem && mv droidmcp-filesystem "$PREFIX/bin/"
```

**Desde el código fuente** — en el dispositivo ([Termux](https://f-droid.org/en/packages/com.termux/), build de F-Droid) o con compilación cruzada:

```bash
pkg install golang git make          # requisitos previos
git clone https://github.com/kahz12/DroidMCP && cd DroidMCP
make build                           # bin/droidmcp-<servidor>, uno por servidor
make install                         # opcional: copia a $PREFIX/bin
```

Desde un PC, `make build-arm64` compila de forma cruzada para `android/arm64`.
Compila para `GOOS=android`, no `linux`: Android mata un binario `linux` la
primera vez que ejecuta un comando.

**Ejecutar** — exporta los requisitos del servidor y arranca el binario; el
endpoint MCP es `http://localhost:<puerto>/mcp` (Streamable HTTP), y el
transporte SSE heredado sigue en `/sse`:

```bash
export DROIDMCP_API_KEY="$(openssl rand -base64 32)"
export DROIDMCP_ROOT="$HOME/workspace"     # nunca lo dejes en "/"

DROIDMCP_PORT=3000 droidmcp-filesystem
```

```bash
curl -fsS http://localhost:3000/healthz
# {"status":"ok","server":"mcp-filesystem","version":"v0.4.1"}
```

## Configuración

Cada ajuste es una variable de entorno con el prefijo `DROIDMCP_`. Compartidas
por todos los servidores:

| Variable | Descripción | Por defecto |
|----------|-------------|-------------|
| `DROIDMCP_TRANSPORT` | `http` (Streamable HTTP en `/mcp` + SSE heredado en `/sse`) o `stdio` (el cliente lanza el binario; sin puerto ni key) | `http` |
| `DROIDMCP_PORT` | Puerto TCP donde escucha el listener HTTP | uno por servidor ([tabla](#servidores)) |
| `DROIDMCP_<SERVER>_RATE_LIMITS` | Topes de llamadas a tools, p. ej. `DROIDMCP_SMS_RATE_LIMITS=send_sms=3/h,*=120/m`; `off` quita uno incorporado | envío de SMS: `10/h` |
| `DROIDMCP_<SERVER>_DISABLED_TOOLS` | Tools a desactivar, p. ej. `DROIDMCP_TERMUX_DISABLED_TOOLS=termux_sms_send`; un nombre desconocido detiene el servidor | sin definir |
| `DROIDMCP_ROOT` | Raíz de archivos, validada al arrancar — obligatoria en `filesystem`, `media`, `sqlite` | — |
| `DROIDMCP_API_KEY` | Key global; si está definida, toda petición debe llevar `X-DroidMCP-Key` | sin definir |
| `DROIDMCP_<SERVER>_KEY` | Key por servidor, p. ej. `DROIDMCP_TERMUX_KEY`; prevalece sobre la global | sin definir |
| `DROIDMCP_TLS_CERT` · `DROIDMCP_TLS_KEY` | Cert y clave PEM; ambas definidas habilitan HTTPS + HSTS | sin definir |
| `DROIDMCP_LOG_LEVEL` · `DROIDMCP_LOG_FORMAT` | `debug`–`error` · `json` o texto | `info` · texto |

Las variables por servidor — tokens de GitHub, la allowlist de `run_command`,
los opt-ins de SSRF y objetivos de escaneo, los límites de historial, las rutas
de `ffmpeg`/`exiftool` — están documentadas en la
[guía de uso](docs/usage.es.md#referencia-de-configuración).

`GET /healthz` siempre responde sin autenticación para que los supervisores
puedan sondear la disponibilidad; el resto de rutas exige la key cuando hay una
configurada, comparada en tiempo constante.

## Integración con clientes

**Claude Code** — registra el servidor con la CLI (`--scope user` lo guarda en
`~/.claude.json` para todos los proyectos):

```bash
claude mcp add --transport http --scope user filesystem http://localhost:3000/mcp \
  --header "X-DroidMCP-Key: $DROIDMCP_API_KEY"
```

**Gemini CLI** — `~/.gemini/settings.json`:

```json
{
  "mcpServers": {
    "filesystem": {
      "httpUrl": "http://localhost:3000/mcp",
      "headers": { "X-DroidMCP-Key": "<tu-key>" }
    }
  }
}
```

**Cliente en el propio dispositivo** (Claude Code o Gemini CLI en Termux) —
olvídate del puerto y la key: con `DROIDMCP_TRANSPORT=stdio` el cliente lanza el
binario y habla con él por stdin/stdout.

```bash
claude mcp add --env DROIDMCP_TRANSPORT=stdio --env DROIDMCP_ROOT="$HOME/workspace" \
  --transport stdio --scope user filesystem -- droidmcp-filesystem
```

El `.mcp.json` por proyecto, la forma stdio de Gemini y el endpoint SSE heredado
están en la [guía de uso](docs/usage.es.md#hablar-con-un-servidor). Cambia a
`https://…` cuando TLS esté configurado.

## Seguridad

El modelo de amenazas completo y el checklist de producción están en
[`docs/security.md`](docs/security.md). La versión corta:

- **Sin modo dev en los servidores sensibles.** `filesystem`, `termux`, `media`,
  `sqlite`, `github`, `sms`, `automation` y `calendar` se niegan a escuchar sin una key
  explícita, y `filesystem`, `media` y `sqlite` exigen además `DROIDMCP_ROOT` —
  así un servidor sin configurar nunca actúa sobre `/` ni corre sin
  autenticación. Por stdio no hay listener, así que no hace falta key.
- **Loopback por diseño.** Todo listener se enlaza a `127.0.0.1` y comprueba las
  cabeceras `Host` y `Origin` contra DNS rebinding; exponerlo más allá del
  dispositivo es una decisión explícita que exige key y TLS.
- **Rutas en sandbox.** Se rechazan rutas absolutas y `..`, se resuelven
  symlinks y se re-verifica el confinamiento en cada ruta que tocan los
  servidores; `mcp-sqlite` además enlaza todos los valores SQL como parámetros.
- **Valores de red conservadores.** `mcp-scraper` bloquea objetivos
  privados/loopback (SSRF) y `mcp-network` bloquea los públicos; ambos son
  opt-ins explícitos.
- **`mcp-termux` es una shell remota.** No arranca sin
  `DROIDMCP_TERMUX_ALLOWLIST` (permitir todo exige un `*` explícito); dale una
  key dedicada, desactiva las tools que no uses con
  `DROIDMCP_TERMUX_DISABLED_TOOLS` y arráncalo solo cuando lo necesites.
- **Logs redactados, releases firmadas.** Los atributos con pinta de secreto se
  reemplazan por `[REDACTED]`; las releases incluyen `SHA256SUMS` con firma de
  cosign.

## Desarrollo

```
cmd/<servidor>/     un paquete main por servidor (filesystem, github, scraper,
                    termux, network, clipboard, media, sqlite, sensors,
                    notifications, contacts, sms, llmproxy, automation,
                    calendar)
internal/           core — servidor compartido (Streamable HTTP · SSE · stdio) ·
                    config · logger · pathsec (confinamiento en la raíz) ·
                    proc (ejecución de programas externos) · phone (reglas de SMS) ·
                    dnsconf (DNS en Android) · localtz (zona horaria de Android) ·
                    termuxapi (wrappers de Termux:API) · buildinfo
docs/               guía de uso (EN/ES) · seguridad · puesta a punto de Termux
scripts/            compilación cruzada ARM64 reproducible
```

Construido con Go 1.26 sobre [mark3labs/mcp-go](https://github.com/mark3labs/mcp-go),
[google/go-github](https://github.com/google/go-github),
[goquery](https://github.com/PuerkitoBio/goquery),
[modernc.org/sqlite](https://gitlab.com/cznic/sqlite),
[mvdan.cc/sh](https://github.com/mvdan/sh) y
[spf13/viper](https://github.com/spf13/viper). El CI aplica `gofmt`, `go vet`,
`go test -race`, `golangci-lint`, `gosec` y `govulncheck`, y compila el destino
ARM64 en cada cambio; las releases etiquetadas se compilan de forma
reproducible y se firman. Los cambios de cada release están en
[CHANGELOG.md](CHANGELOG.md).

Las contribuciones son bienvenidas — lee [CONTRIBUTING.md](CONTRIBUTING.md) y
consulta [ROADMAP.md](ROADMAP.md) para ver el trabajo planificado. Reporta las
vulnerabilidades en privado, como se explica en [SECURITY.md](SECURITY.md).

## Licencia

Publicado bajo la [Licencia MIT](LICENSE).

<div align="center">
<br>

Hecho en Android, para Android — por Ale.

</div>
