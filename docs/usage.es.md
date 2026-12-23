# Guía de uso de DroidMCP

Una referencia completa, tool por tool, para operar los servidores DroidMCP:
cómo funciona el transporte, cada variable de entorno, cada tool con sus
parámetros y valores por defecto exactos, el JSON que devuelve cada una, y
recetas de principio a fin.

Para la configuración inicial en un dispositivo, ver
[`setup-termux.md`](setup-termux.md); para el modelo de amenazas y el checklist
de producción, ver [`security.md`](security.md). Versión en inglés:
[`usage.md`](usage.md).

## Contenido

- [Cómo funcionan los servidores](#cómo-funcionan-los-servidores)
- [Inicio rápido](#inicio-rápido)
- [Referencia de configuración](#referencia-de-configuración)
- [Hablar con un servidor](#hablar-con-un-servidor)
- [Referencia de tools](#referencia-de-tools)
  - [mcp-filesystem](#mcp-filesystem)
  - [mcp-github](#mcp-github)
  - [mcp-scraper](#mcp-scraper)
  - [mcp-termux](#mcp-termux)
  - [mcp-network](#mcp-network)
  - [mcp-clipboard](#mcp-clipboard)
  - [mcp-media](#mcp-media)
  - [mcp-sqlite](#mcp-sqlite)
  - [mcp-sensors](#mcp-sensors)
  - [mcp-notifications](#mcp-notifications)
  - [mcp-contacts](#mcp-contacts)
  - [mcp-sms](#mcp-sms)
  - [mcp-llm-proxy](#mcp-llm-proxy)
  - [mcp-automation](#mcp-automation)
  - [mcp-calendar](#mcp-calendar)
- [Recetas](#recetas)
- [Resolución de problemas](#resolución-de-problemas)

---

## Cómo funcionan los servidores

Cada binario de DroidMCP es un servidor MCP. Por defecto habla el Model Context
Protocol sobre HTTP — Streamable HTTP en `/mcp`, más el transporte HTTP+SSE
anterior en `/sse` para los clientes que aún no se han actualizado — y con
`DROIDMCP_TRANSPORT=stdio` lo habla por stdin/stdout (ver
[Hablar con un servidor](#hablar-con-un-servidor)). Todos comparten el mismo
núcleo, así que el comportamiento operativo descrito aquí es idéntico en todos
ellos.

**Listener solo en loopback.** El listener siempre se enlaza a
`127.0.0.1:<puerto>` — nunca a `0.0.0.0`. Por tanto, un servidor es inalcanzable
desde otros dispositivos por defecto. Para exponer uno deliberadamente debes
poner un proxy inverso (o un reenvío de puertos por SSH / `adb`) delante, y en
ese momento la autenticación y el TLS dejan de ser opcionales. Ver
[`security.md`](security.md).

**Endpoints.** Cada servidor expone estas rutas en su listener HTTP:

| Ruta | Auth | Propósito |
|------|------|-----------|
| `POST /mcp` | requerida si hay key | Streamable HTTP. Transporta todos los mensajes JSON-RPC; la respuesta vuelve en la misma respuesta HTTP. La respuesta a `initialize` fija una cabecera `Mcp-Session-Id` que el cliente reenvía en las peticiones siguientes. `GET /mcp` abre un stream opcional para mensajes iniciados por el servidor y `DELETE /mcp` cierra la sesión. |
| `GET /sse` | requerida si hay key | Transporte SSE heredado. Abre el stream SSE de larga duración. El servidor responde con un evento `endpoint` que indica al cliente a dónde enviar los mensajes. |
| `POST /message` | requerida si hay key | Transporta las llamadas JSON-RPC de una sesión establecida. El cliente aprende la URL exacta del evento `endpoint`. |
| `GET /healthz` | nunca | Sonda de salud. Siempre `200`, siempre sin autenticación. |

**Health check.** `/healthz` devuelve un pequeño documento JSON y omite la
autenticación, para que un supervisor pueda sondearlo sin conocer la key:

```json
{"status":"ok","server":"mcp-filesystem","version":"v0.4.2"}
```

`version` es el tag de git en un release, el `git describe` del checkout con
`make build` (p. ej. `v0.4.0-3-g1a2b3c4`), y `dev` con un `go build` a secas.

**Autenticación.** Cuando hay una key configurada, toda petición excepto
`/healthz` debe enviarla en la cabecera `X-DroidMCP-Key`. La comparación es en
tiempo constante. La key se resuelve por servidor: primero se comprueba
`DROIDMCP_<SERVER>_KEY` (por ejemplo `DROIDMCP_TERMUX_KEY`) y luego la global
`DROIDMCP_API_KEY`. Sin key definida, los servidores de bajo privilegio corren en
**modo dev** — aceptan todas las peticiones y registran `auth=disabled` al
arrancar. `mcp-filesystem`, `mcp-termux`, `mcp-media`, `mcp-sqlite`, `mcp-github`,
`mcp-sms` y `mcp-automation` no tienen modo dev: se niegan a arrancar sin key.
Por stdio no hay listener que proteger — solo el proceso que lanzó el servidor
puede hablar con él —, así que ahí no se necesita ni se comprueba ninguna key,
en ningún servidor.

**Enlace de Host.** El listener se enlaza a `127.0.0.1`, y la cabecera `Host` de
cada petición debe nombrar un destino loopback (`localhost`, `127.0.0.1`, `::1`)
o un hostname en `DROIDMCP_ALLOWED_HOSTS`. Cualquier otro valor recibe `403`, de
modo que una web maliciosa no puede alcanzar un servidor en modo dev vía DNS
rebinding. Cuando un navegador envía una cabecera `Origin`, debe pasar la misma
comprobación (los clientes MCP fuera de un navegador no la envían). Define `DROIDMCP_ALLOWED_HOSTS` (separado por comas, sin puerto) cuando
un proxy inverso o un reenvío de puertos exponga el servidor bajo otro hostname.

**Límites de frecuencia.** `DROIDMCP_<SERVER>_RATE_LIMITS` limita cuántas veces
se puede llamar a cada tool — o, con `*`, al servidor entero —, en cualquier
transporte. Una llamada por encima del límite no se ejecuta; devuelve un
resultado de error como `rate limit: "send_sms" allows 10 calls per hour; retry
in 41m12s`, para que un agente pueda esperar en vez de insistir en bucle. Los
únicos límites incorporados son los de las tools que envían SMS (`send_sms`,
`termux_sms_send`: 10 por hora), porque esos mensajes se cobran y no se pueden
recuperar. Cuenta toda llamada que llega a la tool, tenga éxito o no.

**TLS.** Define `DROIDMCP_TLS_CERT` y `DROIDMCP_TLS_KEY` apuntando a archivos PEM
y el servidor sirve HTTPS y añade una cabecera HSTS. Si solo defines una de las
dos, cae a HTTP plano. Las cabeceras de respuesta `Cache-Control: no-store` y
`X-Content-Type-Options: nosniff` se envían siempre.

**Timeouts y apagado.** El timeout de lectura de cabeceras es de 10s y el de
inactividad de 120s; no hay timeout de escritura porque los streams SSE son de
larga duración. Ante `SIGINT` o `SIGTERM`, el servidor drena las conexiones en
curso durante hasta 10s antes de salir, así que `Ctrl+C` es un apagado limpio.

**Logging.** Los logs van a stderr. `DROIDMCP_LOG_LEVEL` es uno de `debug`,
`info`, `warn`, `error` (por defecto `info`); `DROIDMCP_LOG_FORMAT=json` cambia de
texto a logs estructurados. Se escribe una línea `http` por petición (diferida
hasta que el stream se cierra, en el caso de SSE). Las claves de atributos
sensibles (`token`, `secret`, `password`, `api_key`, `authorization`, `key`) se
reemplazan por `[REDACTED]`, y la cabecera `X-DroidMCP-Key` nunca se registra.

**DNS en Android.** Android no tiene `/etc/resolv.conf`, que es donde un binario
de Go compilado sin cgo —todos los de release— busca los servidores DNS. Si
falta, los servidores usan los de `$PREFIX/etc/resolv.conf` de Termux y lo
registran al arrancar (`DNS: no /etc/resolv.conf, using Termux's nameservers`).
Son resolvers públicos, no los de tu red, así que un nombre de la LAN como
`desktop.lan` no resuelve: usa su IP (por ejemplo en `DROIDMCP_OLLAMA_HOST`) o
pon tu router en ese archivo. Un binario compilado en Termux con cgo usa el
resolver del propio Android.

---

## Inicio rápido

Compila los binarios (instrucciones completas en
[`setup-termux.md`](setup-termux.md)):

```bash
git clone https://github.com/kahz12/DroidMCP
cd DroidMCP
make build          # los binarios se generan en bin/
```

Arranca un servidor. El de filesystem necesita raíz y key, así que es el más
laborioso; el resto siguen la misma forma:

```bash
export DROIDMCP_PORT=3000
export DROIDMCP_ROOT=/storage/emulated/0/Documents
export DROIDMCP_API_KEY="$(openssl rand -base64 32)"
./bin/droidmcp-filesystem
```

Confirma que está vivo desde una segunda shell:

```bash
curl -fsS http://localhost:3000/healthz
# {"status":"ok","server":"mcp-filesystem","version":"v0.4.2"}
```

Luego apunta un cliente MCP a `http://localhost:3000/mcp` con la key en la
cabecera `X-DroidMCP-Key` (ver [Hablar con un servidor](#hablar-con-un-servidor)).

**Ejecutar varios a la vez.** Cada servidor tiene su propio puerto por defecto,
así que pueden correr a la vez sin definir `DROIDMCP_PORT`; defínelo solo para
mover alguno. En Termux, `tmux` da a cada servidor un panel, y `Termux:Boot`
puede exportar las variables y ejecutar los binarios al arrancar el dispositivo.
Los puertos por defecto:

| Servidor | Puerto por defecto | Binario |
|----------|:---:|---------|
| filesystem | `3000` | `droidmcp-filesystem` |
| github | `3001` | `droidmcp-github` |
| scraper | `3002` | `droidmcp-scraper` |
| termux | `3003` | `droidmcp-termux` |
| network | `3004` | `droidmcp-network` |
| clipboard | `3005` | `droidmcp-clipboard` |
| media | `3006` | `droidmcp-media` |
| sqlite | `3007` | `droidmcp-sqlite` |
| sensors | `3008` | `droidmcp-sensors` |
| notifications | `3009` | `droidmcp-notifications` |
| contacts | `3010` | `droidmcp-contacts` |
| sms | `3011` | `droidmcp-sms` |
| llm-proxy | `3012` | `droidmcp-llmproxy` |
| automation | `3013` | `droidmcp-automation` |
| calendar | `3014` | `droidmcp-calendar` |

---

## Referencia de configuración

Todo es una variable de entorno con el prefijo `DROIDMCP_`. Defínela antes de
lanzar el binario.

### Compartidas por todos los servidores

| Variable | Por defecto | Notas |
|----------|-------------|-------|
| `DROIDMCP_TRANSPORT` | `http` | `http`: Streamable HTTP en `/mcp` y SSE heredado en `/sse` sobre un único listener loopback. `stdio`: MCP por stdin/stdout con el proceso que lanzó el servidor — sin listener, así que puerto, TLS y key no se usan. Cualquier otro valor detiene el servidor al arrancar. |
| `DROIDMCP_PORT` | uno por servidor, `3000`–`3014` ([tabla](#inicio-rápido)) | Puerto TCP del listener HTTP (no se usa con stdio). Debe estar en `1`–`65535` o el servidor no arranca. |
| `DROIDMCP_<SERVER>_RATE_LIMITS` | por servidor (solo el envío de SMS tiene uno: `10/h`) | Topes `tool=N/unidad` separados por comas sobre las llamadas a tools, con unidad `s`, `m`, `h` o `d`; `*` limita todas las llamadas al servidor; `off` quita un límite incorporado. P. ej. `DROIDMCP_SMS_RATE_LIMITS=send_sms=3/h,*=120/m`. Ventana deslizante: nunca más de N llamadas en cualquier periodo. Vale en todos los transportes. Un nombre de tool desconocido o una sintaxis inválida detienen el servidor al arrancar. |
| `DROIDMCP_<SERVER>_DISABLED_TOOLS` | sin definir | Tools a desactivar, separadas por comas, p. ej. `DROIDMCP_TERMUX_DISABLED_TOOLS=run_command,termux_sms_send`. Se quitan antes de arrancar: los clientes no las ven ni pueden llamarlas. Un nombre desconocido detiene el servidor al arrancar (y lista los válidos), así un error de tipeo no deja una tool activa. `<SERVER>` es el mismo nombre que en `DROIDMCP_<SERVER>_KEY`. |
| `DROIDMCP_API_KEY` | sin definir | Key global requerida en `X-DroidMCP-Key`. Sin definir = modo dev (excepto filesystem/termux/media/sqlite/github/sms/automation/calendar, que por HTTP se niegan a arrancar sin ella). No se usa por stdio. |
| `DROIDMCP_<SERVER>_KEY` | sin definir | Override por servidor, p. ej. `DROIDMCP_GITHUB_KEY`. Prevalece sobre la global. |
| `DROIDMCP_ALLOWED_HOSTS` | sin definir | Valores de `Host` aceptados además de loopback (separados por comas, sin puerto). Para front-ends con proxy inverso / reenvío de puertos. |
| `DROIDMCP_TLS_CERT` | sin definir | Ruta al certificado PEM. Cert y key deben estar ambos definidos para habilitar HTTPS + HSTS. |
| `DROIDMCP_TLS_KEY` | sin definir | Ruta a la clave privada PEM. |
| `DROIDMCP_LOG_LEVEL` | `info` | `debug`, `info`, `warn` o `error`. |
| `DROIDMCP_LOG_FORMAT` | `text` | `json` para logs estructurados; cualquier otro valor es texto. |

### Por servidor

| Variable | Servidor | Por defecto | Notas |
|----------|----------|-------------|-------|
| `DROIDMCP_ROOT` | filesystem · media · sqlite | ninguno (requerido) | Directorio sobre el que puede actuar el servidor. Debe existir y ser un directorio. filesystem, media y sqlite no arrancan si está sin definir — el default compartido de `/` expondría todo el dispositivo. |
| `DROIDMCP_FILESYSTEM_KEY` | filesystem | sin definir | Requerida (esta o `DROIDMCP_API_KEY`); sin modo dev. |
| `DROIDMCP_MAX_READ_BYTES` | filesystem | `10485760` (10 MiB) | Límite de bytes que un solo `read_file` mantiene en memoria. Valores no numéricos o no positivos se ignoran. |
| `GITHUB_TOKEN` | github | ninguno (requerido) | Personal Access Token. Ver los tres nombres aceptados abajo. |
| `GITHUB_APP_TOKEN` | github | — | Se usa si `GITHUB_TOKEN` no está definido. |
| `GITHUB_FINE_GRAINED_TOKEN` | github | — | Se usa si los dos anteriores no están definidos. |
| `DROIDMCP_GITHUB_KEY` | github | sin definir | Requerida (esta o `DROIDMCP_API_KEY`); sin modo dev — el token da acceso completo a la API de GitHub. |
| `DROIDMCP_SCRAPER_ALLOW_PRIVATE` | scraper | desactivado | Ponlo a `1` para permitir objetivos loopback / RFC1918 / link-local / CGNAT. Desactivado por defecto por seguridad SSRF. |
| `DROIDMCP_TERMUX_KEY` | termux | sin definir | Requerida (esta o `DROIDMCP_API_KEY`); sin modo dev. |
| `DROIDMCP_TERMUX_ALLOWLIST` | termux | ninguna (obligatoria) | Programas que `run_command` puede lanzar, separados por comas: nombres de comando (`ls`) o rutas absolutas. Un nombre listado permite también la ruta absoluta a la que resuelve en el `PATH` del servidor, pero no otro fichero con ese nombre. El servidor no arranca sin ella, ni con una entrada de ruta relativa; `*` (sola) permite explícitamente cualquier programa y registra un aviso. No hace falta si `run_command` está en `DROIDMCP_TERMUX_DISABLED_TOOLS`. |
| `DROIDMCP_NETWORK_ALLOW_PUBLIC` | network | desactivado | Ponlo a `1` para permitir objetivos no privados en scan/`check_ports`. Desactivado por defecto. |
| `DROIDMCP_NETWORK_DB` | network | `~/.droidmcp/network-devices.json` | Ruta al JSON del inventario persistente de dispositivos. |
| `DROIDMCP_CLIPBOARD_HISTORY_ENTRIES` | clipboard | `32` | Máximo de entradas del historial. Acotado a `1`–`1024`. |
| `DROIDMCP_CLIPBOARD_HISTORY_BYTES` | clipboard | `65536` (64 KiB) | Máximo de bytes totales del historial. Acotado a `1024`–`16777216` (16 MiB). |
| `DROIDMCP_MEDIA_KEY` | media | sin definir | Requerida (esta o `DROIDMCP_API_KEY`); sin modo dev. |
| `DROIDMCP_MEDIA_FFMPEG` | media | búsqueda en PATH | Ruta explícita al binario `ffmpeg` usado por `convert_image`, `thumbnail` y `extract_audio`. |
| `DROIDMCP_MEDIA_EXIFTOOL` | media | búsqueda en PATH | Ruta explícita a `exiftool`; cuando está presente, enriquece `get_metadata`. |
| `DROIDMCP_SQLITE_KEY` | sqlite | sin definir | Requerida (esta o `DROIDMCP_API_KEY`); sin modo dev. |
| `DROIDMCP_SMS_KEY` | sms | sin definir | Requerida (esta o `DROIDMCP_API_KEY`); sin modo dev — lee mensajes OTP/2FA y puede enviar SMS reales. |
| `DROIDMCP_OLLAMA_HOST` | llm-proxy | `http://127.0.0.1:11434` | Dirección del demonio Ollama. Acepta `host`, `host:puerto` o una URL completa. El literal IPv4 es deliberado: bajo Termux/proot `localhost` suele resolver solo a `::1`. |
| `DROIDMCP_LLMPROXY_ALLOW_REMOTE` | llm-proxy | off | Ponla a `1` para permitir un demonio fuera del dispositivo/LAN. Desactivada por defecto para que los prompts no salgan de la red; sin ella el servidor no arranca con un host público. |
| `DROIDMCP_LLMPROXY_KEY` | llm-proxy | sin definir | Key por servidor. Ojo al nombre, que no lleva separador: el servidor es `mcp-llm-proxy` pero la variable es `LLMPROXY`, igual que el binario `cmd/llmproxy`. Escribirla mal no da error — el servidor arranca en modo dev sin autenticación. |
| `DROIDMCP_AUTOMATION_KEY` | automation | sin definir | Obligatoria (esta o `DROIDMCP_API_KEY`); sin modo dev — las tareas ejecutan comandos sin supervisión. |
| `DROIDMCP_AUTOMATION_ALLOWLIST` | automation | ninguno (obligatoria) | Nombres de comando o rutas absolutas, separados por comas, que los scripts de las tareas pueden ejecutar. Sin ella el servidor no arranca; no hay un "permitir todo" por defecto. Los builtins (`echo`, `printf`, `test`, …) no necesitan entrada. |
| `DROIDMCP_AUTOMATION_DB` | automation | `~/.droidmcp/automation-tasks.json` | Ruta del almacén de tareas. Las últimas ejecuciones de cada tarea se guardan al lado, un archivo por tarea en un directorio `-history` (`automation-tasks-history/` por defecto). Un almacén de tareas corrupto detiene el servidor al arrancar en vez de sobrescribirse. |
| `DROIDMCP_AUTOMATION_TZ` | automation | `TZ`, después la zona de Android | Zona horaria IANA para las expresiones cron, p. ej. `America/Bogota`. Un nombre desconocido detiene el servidor al arrancar. |
| `DROIDMCP_CALENDAR_KEY` | calendar | sin definir | Obligatoria (esta o `DROIDMCP_API_KEY`); sin modo dev — el servidor guarda la contraseña de la cuenta CalDAV. |
| `DROIDMCP_CALDAV_URL` | calendar | ninguna (obligatoria) | Dirección CalDAV de la cuenta: la raíz DAV del servidor, el calendar home o la URL de un calendario ([ejemplos](#mcp-calendar)). Debe ser `https` salvo que el host esté en la red local (loopback, rangos privados o CGNAT, como una dirección de Tailscale), y no puede llevar credenciales. |
| `DROIDMCP_CALDAV_USERNAME` | calendar | sin definir | Nombre de la cuenta. Va junto con la contraseña, o ninguna de las dos para un servidor sin autenticación. |
| `DROIDMCP_CALDAV_PASSWORD` | calendar | sin definir | Contraseña, mejor una contraseña de aplicación que el proveedor emita solo para este cliente. |
| `DROIDMCP_CALENDAR_DEFAULT` | calendar | el primer calendario escribible | Calendario (nombre o ruta) que usa `create_event` cuando la llamada no indica ninguno. |
| `DROIDMCP_CALENDAR_TZ` | calendar | `TZ`, después la zona de Android | Zona horaria IANA en la que se muestran las horas y se leen las horas locales sin desfase. Un nombre desconocido detiene el servidor al arrancar. |

El token de GitHub se resuelve en orden: `GITHUB_TOKEN`, luego
`GITHUB_APP_TOKEN`, luego `GITHUB_FINE_GRAINED_TOKEN`. Se usa el primero que esté
definido y se valida al arrancar con una llamada `GET /user`; un token inválido
falla el servidor de inmediato en lugar de fallar cada llamada a una tool más
tarde.

---

## Hablar con un servidor

Deja que un cliente que entienda MCP gestione la sesión. Cada servidor ofrece tres
transportes; usa el primero que soporte tu cliente:

| Transporte | Cómo llegar | Notas |
|------------|-------------|-------|
| Streamable HTTP | `http://localhost:<puerto>/mcp` | El transporte MCP actual, soportado por Claude Code y Gemini CLI. |
| SSE (heredado) | `http://localhost:<puerto>/sse` | Para clientes que solo hablan el transporte HTTP+SSE anterior. Mismo listener, misma key. |
| stdio | el cliente lanza el binario con `DROIDMCP_TRANSPORT=stdio` | Para un cliente que corre en el propio dispositivo (Claude Code o Gemini CLI dentro de Termux). Sin puerto, sin key, nada que mantener corriendo: el servidor vive lo que dura la sesión del cliente. Esto último importa en `mcp-automation` — sus tareas solo se disparan mientras el cliente está abierto, así que córrelo por HTTP para mantener las programaciones. |

**Claude Code** — registra el servidor con la CLI. `--scope user` lo deja
disponible en todos los proyectos (se guarda en `~/.claude.json`):

```bash
claude mcp add --transport http --scope user filesystem http://localhost:3000/mcp \
  --header "X-DroidMCP-Key: $DROIDMCP_API_KEY"
```

Para compartir la entrada con un proyecto, versiona un `.mcp.json` en su raíz.
Claude Code expande `${VAR}` dentro, así la key no queda escrita en el archivo:

```json
{
  "mcpServers": {
    "filesystem": {
      "type": "http",
      "url": "http://localhost:3000/mcp",
      "headers": { "X-DroidMCP-Key": "${DROIDMCP_API_KEY}" }
    }
  }
}
```

Por stdio, Claude Code arranca el binario por su cuenta:

```bash
claude mcp add --env DROIDMCP_TRANSPORT=stdio --env DROIDMCP_ROOT="$HOME/workspace" \
  --transport stdio --scope user filesystem -- droidmcp-filesystem
```

Deja una opción como `--transport` entre el último `--env` y el nombre del
servidor; si no, la CLI lee el nombre como otro par `KEY=valor`.

**Gemini CLI** — `~/.gemini/settings.json` (o `.gemini/settings.json` en un
proyecto). Streamable HTTP va en `httpUrl`; el endpoint SSE heredado iría en
`url`:

```json
{
  "mcpServers": {
    "filesystem": {
      "httpUrl": "http://localhost:3000/mcp",
      "headers": { "X-DroidMCP-Key": "<pega-la-key>" }
    }
  }
}
```

Lo mismo desde la CLI:
`gemini mcp add --transport http --header "X-DroidMCP-Key: $DROIDMCP_API_KEY" filesystem http://localhost:3000/mcp`.

Por stdio:

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "droidmcp-filesystem",
      "env": {
        "DROIDMCP_TRANSPORT": "stdio",
        "DROIDMCP_ROOT": "$HOME/workspace"
      }
    }
  }
}
```

Gemini CLI quita del entorno que pasa a los servidores stdio las variables cuyo
nombre contiene `KEY`, `TOKEN`, `SECRET` y similares. Lista en `env` todo lo que
necesite el servidor — para `mcp-github`, `"GITHUB_TOKEN": "$GITHUB_TOKEN"` (los
valores de `env` se expanden desde tu shell).

Cambia el esquema a `https://` una vez que el TLS esté configurado.

**Inspección manual.** Streamable HTTP es petición/respuesta normal, así que
`curl` puede conducir una sesión. Envía `initialize`, guarda el `Mcp-Session-Id`
que fija la respuesta y reenvíalo en cada llamada:

```bash
H=(-H "X-DroidMCP-Key: $DROIDMCP_API_KEY" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
curl -sD - "${H[@]}" http://localhost:3000/mcp \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}'
curl -s "${H[@]}" -H "Mcp-Session-Id: <de-la-respuesta>" http://localhost:3000/mcp \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
```

Para algo interactivo, el [MCP Inspector](https://github.com/modelcontextprotocol/inspector)
es más cómodo. El health check no necesita key:

```bash
curl -fsS http://localhost:3000/healthz
```

En la referencia de tools de abajo, los argumentos son el objeto JSON que un
cliente envía como `arguments` de una petición `tools/call`. «Requerido»
significa que la llamada falla con un resultado de error si el argumento falta.

---

## Referencia de tools

Notación para cada tabla: **Requerido** marca los argumentos que deben estar
presentes; **Por defecto** es el valor usado cuando el argumento se omite. Salvo
que se indique lo contrario, las rutas de tipo string en `mcp-filesystem` son
relativas a `DROIDMCP_ROOT`.

### mcp-filesystem

Operaciones de archivos en sandbox bajo `DROIDMCP_ROOT`. Las rutas se validan en
cada llamada: se rechazan las rutas absolutas, se rechaza el traversal con `..`, y
los symlinks se resuelven y re-verifican para que un enlace dentro de la raíz no
pueda apuntar fuera de ella. Este servidor requiere tanto `DROIDMCP_ROOT` como una
key, y no tiene modo dev. Los mensajes de error nombran las rutas relativas a la
raíz (`rename a.txt b/c.txt: …`) y nunca revelan dónde está la raíz en el
dispositivo; `mcp-media` y `mcp-sqlite` hacen lo mismo.

**`read_file`** — lee un archivo, opcionalmente un rango de bytes.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `path` | string | sí | — | Ruta del archivo relativa a la raíz. |
| `offset` | number | no | `0` | Byte de inicio de lectura. Debe ser no negativo. |
| `length` | number | no | `0` | Máximo de bytes a leer; `0` lee hasta el final. Debe ser no negativo y no exceder `DROIDMCP_MAX_READ_BYTES`. |

Una lectura sin límite de un archivo mayor que el tope devuelve un error que te
indica paginarlo con `offset`/`length` en lugar de truncar en silencio.

**`read_file_lines`** — lee un rango de líneas inclusivo, indexado desde 1.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `path` | string | sí | — | Ruta del archivo relativa a la raíz. |
| `start` | number | sí | — | Primera línea (indexada desde 1). Debe ser `>= 1`. |
| `end` | number | no | `0` | Última línea, inclusive. `0` significa fin de archivo; si no, debe ser `>= start`. |

**`write_file`** — escribe o crea un archivo. Los directorios padre se crean
(`0755`); el archivo se escribe `0644`, sobrescribiendo cualquier contenido
existente.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `path` | string | sí | Ruta del archivo relativa a la raíz. |
| `content` | string | sí | Contenido a escribir. |

**`list_directory`** — lista un directorio como un array JSON de entradas. Cada
entrada es `{name, type, size, mode, mode_octal, modified, uid, gid}` donde
`type` es `file`, `dir`, `symlink` u `other`, `modified` es RFC3339 UTC, y
`uid`/`gid` están presentes solo en Unix.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `path` | string | sí | Ruta del directorio relativa a la raíz. |

**`stat`** — metadatos de una sola ruta, con la misma forma que una entrada de
`list_directory`. Usa `Lstat`, así que un symlink se reporta como `symlink` en
lugar de seguirse.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `path` | string | sí | Ruta relativa a la raíz. |

**`search_files`** — búsqueda recursiva por nombre. Proporciona exactamente uno
de `pattern` o `regex`; el patrón/regex se aplica contra el nombre de cada
entrada. Devuelve rutas relativas a la raíz de búsqueda, una por línea, o
`No matches found`.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `root` | string | no | `.` | Directorio desde donde empezar (relativo a la raíz). |
| `pattern` | string | uno de | — | Glob (sintaxis `filepath.Match`). Excluyente con `regex`. |
| `regex` | string | uno de | — | Expresión regular. Excluyente con `pattern`. |
| `max_results` | number | no | `0` | Detenerse tras esta cantidad de coincidencias; `0` = sin límite. |

**`delete_file`** — elimina un archivo o directorio. Una ruta que no existe es
un error, con o sin `recursive`, y la raíz misma (`.`) nunca se elimina.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `path` | string | sí | — | Ruta relativa a la raíz. |
| `recursive` | boolean | no | `false` | Elimina directorios no vacíos recursivamente. Sin él, un directorio no vacío da error con una pista. |

**`move_file`** — mueve o renombra. Respaldado por `os.Rename`, así que origen y
destino deben estar en el mismo sistema de archivos. Crea los directorios padre
que falten en el destino, como `write_file` y `copy_file`; mover la raíz misma,
o un directorio dentro de su propio subárbol, se rechaza.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `source` | string | sí | Ruta origen relativa a la raíz. |
| `destination` | string | sí | Ruta destino relativa a la raíz. |

**`copy_file`** — copia un archivo, o copia recursivamente un árbol de
directorios. Los modos de archivo se preservan (una copia hecha a través de un
symlink conserva el modo del destino del enlace); los symlinks encontrados durante
una copia de directorio se omiten. Un directorio no se puede copiar dentro de sí
mismo ni sobre uno de sus ancestros, tampoco mediante un alias por symlink, y el
origen debe ser un archivo regular o un directorio (un FIFO se rechaza).

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `source` | string | sí | Ruta origen relativa a la raíz. |
| `destination` | string | sí | Ruta destino relativa a la raíz. |

### mcp-github

Operaciones completas de GitHub vía token, construidas sobre `google/go-github`.
Como el token puede leer repos privados y hacer push de commits/PRs, este
servidor **requiere una key y no tiene modo dev** (`DROIDMCP_GITHUB_KEY` o
`DROIDMCP_API_KEY`). Las llamadas de listado aceptan `per_page` (máx 100, por
defecto 30) y `page` (por defecto 1); las respuestas incluyen un bloque
`_rate_limit`, y un error de rate-limit expone la hora de reset para que un
agente pueda esperar. `owner` y `repo` son requeridos en toda tool con ámbito de
repositorio.

**Repositorios**

| Tool | Args requeridos | Args opcionales |
|------|-----------------|-----------------|
| `list_repos` | — | `per_page`, `page` |
| `get_repo` | `owner`, `repo` | — |
| `list_branches` | `owner`, `repo` | `protected_only` (bool), `per_page`, `page` |
| `list_tags` | `owner`, `repo` | `per_page`, `page` |
| `list_releases` | `owner`, `repo` | `per_page`, `page` |
| `list_commits` | `owner`, `repo` | `sha` (SHA/rama de inicio), `path` (solo commits que lo tocan), `author`, `per_page`, `page` |
| `get_commit` | `owner`, `repo`, `sha` (SHA, rama o tag) | — |
| `fork_repo` | `owner`, `repo` | `organization` (destino del fork), `name` (renombrar el fork), `default_branch_only` (bool) |

**Issues**

| Tool | Args requeridos | Args opcionales |
|------|-----------------|-----------------|
| `create_issue` | `owner`, `repo`, `title` | `body`, `labels` (array) |
| `list_issues` | `owner`, `repo` | `state` (`open` por defecto, `closed`, `all`), `per_page`, `page` |
| `comment_issue` | `owner`, `repo`, `number`, `body` | — |
| `close_issue` | `owner`, `repo`, `number` | `state_reason` (`completed` por defecto, `not_planned`) |
| `label_issue` | `owner`, `repo`, `number`, `labels` (array) | `replace` (bool: reemplazar vs añadir) |

`comment_issue` funciona tanto en issues como en pull requests (un PR es un issue
en la API de GitHub).

**Pull requests**

| Tool | Args requeridos | Args opcionales |
|------|-----------------|-----------------|
| `get_pr` | `owner`, `repo`, `number` | — |
| `create_pr` | `owner`, `repo`, `title`, `head`, `base` | `body`, `draft` (bool) |
| `review_pr` | `owner`, `repo`, `number`, `event` (`APPROVE`, `REQUEST_CHANGES`, `COMMENT`) | `body` (requerido cuando `event` es `REQUEST_CHANGES`) |
| `merge_pr` | `owner`, `repo`, `number` | `commit_title`, `commit_message`, `merge_method` (`merge` por defecto, `squash`, `rebase`), `sha` (mergear solo si el head coincide) |

**Archivos**

| Tool | Args requeridos | Args opcionales |
|------|-----------------|-----------------|
| `get_file` | `owner`, `repo`, `path` | `ref` (commit/rama/tag; por defecto la rama por defecto del repo). El Base64 se decodifica automáticamente. |
| `commit_file` | `owner`, `repo`, `path`, `content`, `message` | `branch` (por defecto la rama por defecto del repo). Crea o actualiza el archivo vía la Content API. |

**Búsqueda**

| Tool | Args requeridos | Args opcionales |
|------|-----------------|-----------------|
| `search_code` | `query` | `sort` (`indexed`), `order` (`asc`/`desc`, por defecto `desc`), `per_page`, `page`. La query usa la sintaxis de búsqueda de GitHub, p. ej. `language:go addr in:file repo:owner/name`. |
| `search_issues` | `query` | `sort` (`comments`/`created`/`updated`), `order`, `per_page`, `page`. Busca issues y PRs. |

### mcp-scraper

Scraping sin Chromium sobre `net/http` + `goquery`. **La protección SSRF está
activada por defecto**: los objetivos que resuelven a loopback, RFC1918, ULA
IPv6, link-local, multicast o rangos CGNAT se rechazan salvo que
`DROIDMCP_SCRAPER_ALLOW_PRIVATE=1`. Las peticiones van siempre directas al
objetivo: `HTTP_PROXY`/`HTTPS_PROXY` se ignoran, porque a través de un proxy la
comprobación de direcciones vería el proxy y no el objetivo. Las respuestas se
cachean en un LRU en memoria con un TTL de 5 minutos (las llamadas simultáneas a
la misma página comparten una sola petición); los cuerpos de respuesta se
limitan a 10 MiB.

**Argumentos comunes** — aceptados por toda tool del scraper:

| Argumento | Tipo | Por defecto | Descripción |
|-----------|------|-------------|-------------|
| `headers` | object | — | Mapa de nombre de cabecera de petición a valor. |
| `user_agent` | string | — | Sobrescribe el `User-Agent` para esta petición. |
| `timeout_seconds` | number | `20` | Timeout por petición. Máx `60`. |
| `no_cache` | boolean | `false` | Evita la caché de respuestas para esta llamada. |
| `wait_selector` | string | — | Reintenta el fetch hasta que este selector CSS coincida (útil para páginas renderizadas en servidor / con carga diferida). |
| `wait_attempts` | number | `3` | Máximo de reintentos cuando `wait_selector` está definido. Máx `10`. |
| `wait_interval_ms` | number | `1000` | Retardo entre reintentos cuando `wait_selector` está definido. |

**Argumentos específicos de cada tool:**

| Tool | Args requeridos | Args opcionales extra | Devuelve |
|------|-----------------|-----------------------|----------|
| `fetch_page` | `url` (solo http/https) | — | JSON `{url, status, headers, body, ...}`. |
| `extract_text` | `url` | `selector` (por defecto `<body>`) | Texto visible limpio, con un espacio entre bloques y celdas de tabla. |
| `extract_links` | `url` | `selector` (por defecto `a[href]`) | URLs absolutas con texto de ancla y `rel`. |
| `extract_table` | `url` | `selector` (por defecto `table`) | Tablas como JSON estructurado: un objeto por fila, con las celdas de cabecera como claves. El `<th>` propio de una fila cuenta como celda, una columna sin cabecera es `colN` (desde 0) y una repetida lleva `_2`, `_3`, …. |
| `extract_metadata` | `url` | — | Título, descripción, canonical, `og:*`, `twitter:*`. |
| `search_in_page` | `url`, `query` | `regex` (bool), `case_sensitive` (bool), `selector` (por defecto `<body>`), `max_results` (por defecto `20`, máx `100`), `context_chars` (por defecto `80`, máx `500`) | Coincidencias con contexto alrededor. |

Las páginas en otra codificación (`Content-Type`, `<meta charset>` o marca de
orden de bytes) se convierten a UTF-8.

Para `search_in_page`, `query` es texto literal salvo que `regex` sea `true`, en
cuyo caso es una expresión regular de Go; la coincidencia es insensible a
mayúsculas salvo que `case_sensitive` sea `true`.

### mcp-termux

Acceso directo al entorno Termux. Este servidor entrega al llamante autoridad
real sobre el dispositivo, así que **requiere una key y no tiene modo dev**. Las
tools envoltorio `termux_*` necesitan además el paquete `termux-api` y la app
Termux:API (ver [`setup-termux.md`](setup-termux.md)).

**`run_command`** — ejecuta un programa. Corre el binario directamente sin shell,
así que no hay expansión de globs/pipes/redirecciones: pasa los argumentos por
`args`, no como una sola cadena. Devuelve JSON `{stdout, stderr, exit_code, ...}`;
cada stream de salida se limita a 1 MiB.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `command` | string | sí | — | El programa a ejecutar (sin shell). |
| `args` | string[] | no | `[]` | Argumentos pasados al programa. |
| `cwd` | string | no | — | Directorio de trabajo para el proceso hijo. |
| `env_extra` | object | no | — | Variables de entorno extra sobre el entorno padre. `PATH` y las variables que pueden hacer que un programa ejecute otro código (`LD_*`, `DYLD_*`, `BASH_ENV`, `ENV`, `BASH_FUNC_*`, `SHELLOPTS`, `BASHOPTS`) se rechazan — podrían burlar la allowlist. |
| `timeout_seconds` | number | no | `30` | Timeout por llamada. Máx `300`. |

El programa recibe el entorno del servidor sin las variables cuyo nombre parece
una credencial (ver `read_env`), como `DROIDMCP_TERMUX_KEY` o `GITHUB_TOKEN`. Si
un programa necesita un valor así, que lo tome de un archivo propio o de
`env_extra`.

`command` debe estar permitido por `DROIDMCP_TERMUX_ALLOWLIST` o la llamada se
rechaza: un nombre de comando tiene que estar listado tal cual, y una ruta
absoluta tiene que estar listada ella misma o ser el archivo al que resuelve un
nombre listado en el `PATH` del servidor (con `ls` listado funciona
`/data/data/com.termux/files/usr/bin/ls`, pero no una copia llamada `ls` en otro
sitio). Las rutas relativas como `./ls` se rechazan. La variable es obligatoria: el servidor no arranca sin ella, y permitir
todo exige un `*` explícito. Ten en cuenta que la allowlist es un control grueso:
un intérprete permitido (`sh`, `python`, …) puede ejecutar otro código, así que
trátala como reducción del radio de impacto, no como un sandbox estricto. Si solo
quieres los envoltorios de Termux:API de abajo, desactiva `run_command` con
`DROIDMCP_TERMUX_DISABLED_TOOLS=run_command` y no hace falta allowlist.

**`install_pkg`** — instala un paquete vía `pkg install -y`.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `package` | string | sí | — | Nombre de un paquete de los repositorios configurados, p. ej. `openssh`. Se rechazan las rutas, los archivos `.deb`, las versiones (`nombre=1.0`) y un `-` final (que pide a apt desinstalar el paquete). |
| `timeout_seconds` | number | no | `30` | Timeout por llamada. Máx `300`. |

**`list_pkgs`** — lista los paquetes instalados. Sin argumentos.

**`read_env`** — lee variables de entorno. Devuelve `{name, value}` para una
variable nombrada, o `{vars: {...}}` cuando se omite `name`. Los valores de las
variables cuyo nombre parece una credencial — con `TOKEN`, `SECRET`, `PASSWORD`,
`API_KEY` o `KEY` como palabra, como `GITHUB_TOKEN` o `DROIDMCP_TERMUX_KEY` —
vuelven como `[REDACTED]` y sus nombres se listan en `redacted`, para que un
modelo con prompt injection no pueda leer los secretos del propio servidor.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `name` | string | no | Variable a leer; omítela para listar todas. |

**`get_storage`** — uso de almacenamiento (bytes total/usado/disponible). Sin
`path`, reporta el home de Termux, el prefix y el almacenamiento compartido.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `path` | string | no | Inspecciona esta ruta en lugar del conjunto por defecto. |

**Envoltorios de Termux:API** (necesitan `termux-api`). Ejecutan comandos fijos,
no elegidos por quien llama, así que corren sin estar en la allowlist; desactiva
los que no quieras con `DROIDMCP_TERMUX_DISABLED_TOOLS` (también `install_pkg` y
`list_pkgs`):

| Tool | Args requeridos | Args opcionales |
|------|-----------------|-----------------|
| `termux_battery_status` | — | `timeout_seconds` |
| `termux_location` | — | `provider` (`gps` por defecto, `network`, `passive`), `request` (`once` por defecto, `last`; `updates` se rechaza porque emite sin fin), `timeout_seconds` |
| `termux_notification` | — | `title`, `content`, `id` (reutilízalo para reemplazar una notificación previa) |
| `termux_toast` | `text` | — |
| `termux_sms_send` | `number` (dígitos con `+` opcional, separados por comas, 10 como máximo), `text` | — (requiere permiso de SMS concedido a Termux:API). Envía un mensaje real; se valida igual que `send_sms` de `mcp-sms` (cuerpo de 4000 caracteres como máximo), con el cuerpo por stdin, y está limitado por defecto a 10 por hora (`DROIDMCP_TERMUX_RATE_LIMITS`). |
| `termux_tts_speak` | `text` | `language` (BCP47, p. ej. `en-US`), `rate` (`1.0` = normal), `pitch` (`1.0` = normal) |

### mcp-network

Descubrimiento de LAN mediante sondas TCP concurrentes. **Los objetivos deben
estar en un rango privado por defecto**; pon `DROIDMCP_NETWORK_ALLOW_PUBLIC=1`
para permitir hosts públicos. Los resultados de escaneo se persisten en el
inventario en `DROIDMCP_NETWORK_DB` (por defecto
`~/.droidmcp/network-devices.json`) y son lo que leen `list_devices` /
`get_device_info`.

**`scan_network`** — escanea una subred en busca de hosts activos. Devuelve JSON
por host con IP, MAC (de ARP) y puertos abiertos, y los registra en el inventario.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `subnet` | string | no | autodetectada | CIDR a escanear, p. ej. `192.168.1.0/24`. Vacío autodetecta la subred local desde la máscara de interfaz del kernel. Android 11+ oculta las interfaces a las apps, así que ahí escanea la `/24` alrededor de la IP del Wi-Fi (requiere Termux:API) y lo indica en `note`. |
| `timeout_seconds` | number | no | `30` | Timeout por llamada. Máx `120`. |

**`check_ports`** — chequeo TCP concurrente de puertos en un host. Devuelve
`{host, resolved, ports: [{port, open, unchecked}], note}`. Un puerto que el
timeout no dejó sondear lleva `"unchecked": true`: su estado es desconocido, no
cerrado, y `note` lo indica.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `host` | string | sí | — | IP o hostname. |
| `ports` | string | no | conjunto común | Puertos separados por comas. El conjunto por defecto es `21,22,23,25,53,80,110,135,139,143,443,445,993,995,1723,3306,3389,5900,8080`. |
| `timeout_seconds` | number | no | `15` | Timeout por llamada. Máx `60`. |

**`nslookup`** — DNS directo. Devuelve `{host, addrs}`.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `host` | string | sí | Hostname a resolver. |

**`reverse_dns`** — DNS inverso. Devuelve `{ip, names}`.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `ip` | string | sí | Dirección IP a consultar. |

**`traceroute`** — traza la ruta hasta un host. Ejecuta `traceroute` o
`tracepath`; este último no necesita root.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `host` | string | sí | — | Host objetivo. |
| `max_hops` | number | no | `30` | Máximo de saltos TTL a sondear. |
| `timeout_seconds` | number | no | `30` | Timeout por llamada. Máx `120`. |

**`network_info`** — metadatos locales: gateway por defecto (de
`/proc/net/route`), servidores DNS, interfaces y subred detectada. Sin argumentos.
En Android 11+ las apps no pueden leer las interfaces ni `/proc/net/route`, así
que verás los servidores DNS y la `/24` supuesta del Wi-Fi, señalada en `note`.

**`list_devices`** — todos los dispositivos recordados de ejecuciones previas de
`scan_network`. Sin argumentos. Vacío hasta que ejecutes un escaneo.

**`get_device_info`** — detalles recordados (MAC, puertos abiertos, primera/última
vez visto) de un dispositivo.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `device` | string | sí | IP o MAC vista en un escaneo previo. |

### mcp-clipboard

Puente del portapapeles entre Android y el agente. Requiere el paquete
`termux-api` y la app Termux:API; sin ellos las tools fallan con una pista que
nombra el paso que falta. Las escrituras también se registran en un historial
acotado en el proceso (por defecto 32 entradas / 64 KiB, configurable con las dos
variables `..._HISTORY_...`).

**`get_clipboard`** — lee el portapapeles. Devuelve
`{text, bytes_len, base64, is_utf8, truncated, note}`; el contenido binario es
recuperable desde `base64`. Sin argumentos. Desde Android 10 solo la app en
primer plano (o el teclado) puede leer el portapapeles: una lectura con Termux en
segundo plano vuelve vacía, sin error. Por eso un resultado vacío trae un `note`
que avisa de que no prueba que el portapapeles esté vacío; pon Termux en primer
plano y vuelve a leer para confirmarlo.

**`set_clipboard`** — escribe el portapapeles y reemplaza su contenido.
Proporciona exactamente uno de `text` o `text_base64`; proporcionar ambos o
ninguno es un error. Por la restricción anterior, el contenido previo
normalmente no se puede leer antes desde segundo plano, así que no se puede
restaurar después.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `text` | string | uno de | Texto UTF-8 a escribir. |
| `text_base64` | string | uno de | Bytes codificados en base64, para contenido no UTF-8/binario. |

**`clear_clipboard`** — limpia el portapapeles del sistema y el historial en el
proceso. Devuelve `{ok, history_cleared}`. Sin argumentos.

**`clipboard_history`** — el historial de escrituras en el proceso, del más
antiguo al más reciente. Sin argumentos.

### mcp-media

Navegación y transformación de medios del dispositivo bajo `DROIDMCP_ROOT`. Las
rutas se validan igual que en `mcp-filesystem` — se rechazan las rutas absolutas y
el `..`, y los symlinks se resuelven y re-verifican para que un enlace dentro de la
raíz no pueda apuntar fuera. Como filesystem, este servidor **requiere tanto
`DROIDMCP_ROOT` como una key y no tiene modo dev**: lee y escribe archivos y lanza
subprocesos. `list_media` y las dimensiones de imagen son Go puro; las tools de
transformación usan `ffmpeg` (`pkg install ffmpeg`), y `get_metadata` se enriquece
con `exiftool` cuando está instalado. Cada `path`/`source`/`destination` es
relativo a `DROIDMCP_ROOT`.

**`list_media`** — lista archivos de medios bajo un directorio. Devuelve un array
JSON de `{name, path, type, ext, size, modified}` donde `type` es `image`, `video`
o `audio`, `path` es relativo a la raíz y `modified` es RFC3339 UTC. Los archivos
que no son medios se omiten.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `path` | string | no | `.` | Directorio a escanear, relativo a la raíz. |
| `types` | string[] | no | todos | Filtra por tipo: cualquiera de `image`, `video`, `audio`. |
| `recursive` | boolean | no | `false` | Desciende a subdirectorios. |
| `max_results` | number | no | `0` | Detenerse tras esta cantidad de coincidencias; `0` = sin límite. |

**`get_metadata`** — metadatos de un archivo de medios. Siempre devuelve
`{path, type, ext, size, modified}`; añade `width`/`height` para las imágenes cuyo
encabezado puede decodificar la stdlib (JPEG, PNG, GIF), y un objeto `exif` con el
conjunto completo de tags cuando `exiftool` está instalado (los campos con ruta
absoluta se eliminan).

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `path` | string | sí | Archivo de medios relativo a la raíz. |

**`convert_image`** — convierte una imagen y/o la redimensiona vía `ffmpeg`. El
formato de salida se toma de la extensión del destino. Devuelve JSON
`{ok, tool, source, destination, exit_code, duration_ms}`; un exit distinto de cero
expone el final del stderr de ffmpeg. La salida se escribe junto al destino con un
nombre temporal y solo ocupa su lugar cuando la ejecución acaba bien, así que una
ejecución fallida, o una que no produce nada, deja como estaba un destino ya
existente; `error` dice entonces el motivo cuando ffmpeg no lo da. Los orígenes
que hacen que ffmpeg abra otros archivos, como las listas (`.m3u8`) y los scripts
`concat`, se rechazan: lo que nombran podría estar fuera de la raíz.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `source` | string | sí | — | Imagen origen relativa a la raíz. |
| `destination` | string | sí | — | Destino relativo a la raíz; la extensión elige el formato. Debe diferir de `source`. |
| `width` | number | no | `0` | Ancho objetivo en px. `0` mantiene el aspecto según `height` (o el original si ambos son `0`). |
| `height` | number | no | `0` | Alto objetivo en px. `0` mantiene el aspecto según `width`. |
| `quality` | number | no | — | Calidad `1`–`100` (mayor es mejor). Se aplica solo a destinos JPEG. |
| `timeout_seconds` | number | no | `120` | Timeout por llamada. Máx `600`. |

**`thumbnail`** — un único frame escalado de una imagen o vídeo vía `ffmpeg`. Para
vídeo, el frame se toma en `timestamp`. Misma forma de resultado que `convert_image`.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `source` | string | sí | — | Medio origen relativo a la raíz. |
| `destination` | string | sí | — | Imagen destino relativa a la raíz. Debe diferir de `source`. |
| `width` | number | no | `320` | Ancho de la miniatura en px (alto automático si se omite). |
| `height` | number | no | `0` | Alto de la miniatura en px; `0` mantiene la relación de aspecto. |
| `timestamp` | string | no | `0` | Para vídeo: posición de búsqueda, segundos (`5`) o `HH:MM:SS` (`00:00:05`). |
| `timeout_seconds` | number | no | `120` | Timeout por llamada. Máx `600`. |

**`extract_audio`** — extrae la pista de audio de un vídeo vía `ffmpeg -vn`. Por
defecto la pista se copia sin recodificar. Misma forma de resultado que
`convert_image`.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|-------------|-------------|
| `source` | string | sí | — | Vídeo origen relativo a la raíz. |
| `destination` | string | sí | — | Audio destino relativo a la raíz. Debe diferir de `source`. |
| `codec` | string | no | `copy` | Codec de audio, p. ej. `mp3`, `aac`, `flac`. `copy` re-multiplexa sin recodificar. |
| `bitrate` | string | no | — | Bitrate objetivo al recodificar, p. ej. `192k`. Se ignora cuando `codec` es `copy`. |
| `timeout_seconds` | number | no | `120` | Timeout por llamada. Máx `600`. |

Las tools de transformación fallan con una pista de instalación cuando no se
encuentra `ffmpeg`. Define `DROIDMCP_MEDIA_FFMPEG` / `DROIDMCP_MEDIA_EXIFTOOL` para
fijar un binario concreto.

---

### mcp-sqlite

Bases de datos SQLite locales almacenadas como archivos bajo `DROIDMCP_ROOT`. El
motor es `modernc.org/sqlite`, una implementación en Go puro, así que el binario no
necesita CGO ni `libsqlite3`. Las rutas se validan igual que en `mcp-filesystem` —
se rechazan rutas absolutas y `..`, y los symlinks se resuelven y re-verifican.
Como filesystem, este servidor **requiere `DROIDMCP_ROOT` y una key y no tiene modo
dev**: crea archivos y ejecuta SQL arbitrario.

Cada `db` y `destination` es relativo a `DROIDMCP_ROOT`. Todos los valores del
usuario deben pasarse por el array `args` en lugar de formatearse dentro del texto
SQL: se enlazan como parámetros, que es lo que mantiene las sentencias a salvo de
inyección. Usa marcadores `?` en `sql`, uno por cada elemento de `args`, en orden.
Se aceptan números, cadenas, booleanos y `null`; un número entero se enlaza como
entero.

Solo `open_db` crea una base de datos — `query`, `execute`, `list_tables`,
`describe_table` y `export_csv` devuelven un error para una ruta que aún no existe,
así un error de tipeo nunca crea en silencio una base vacía. Las conexiones se
agrupan y reutilizan entre llamadas dentro de un servidor en marcha, con un único
escritor para que las llamadas concurrentes no compitan por el archivo.

**`open_db`** — abre una base de datos, creando el archivo (y los directorios
padre que falten) si no existe. Devuelve `{path, created, sqlite_version}`, donde
`created` es `true` solo cuando esta llamada creó el archivo. Llamarla primero es
opcional; las demás tools abren una base existente de forma perezosa.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `db` | string | sí | Ruta del archivo de base de datos relativa a la raíz, p. ej. `data/app.db`. |

**`query`** — ejecuta una sentencia de solo lectura y devuelve sus filas. Corre
sobre una conexión abierta en solo lectura (`mode=ro`), así que el motor de
SQLite rechaza cualquier escritura — incluida una apilada tras un `SELECT`
(`SELECT 1; DELETE …`) o antepuesta con un CTE (`WITH … DELETE …`); el chequeo de
palabra clave inicial (`SELECT`, `WITH`, `PRAGMA`, `EXPLAIN`, `VALUES`) es solo un
error temprano más amable que te apunta a `execute`. `query`, `execute` y
`export_csv` rechazan `ATTACH DATABASE` y `VACUUM … INTO`, que toman una ruta de
archivo del propio SQL y esquivarían el confinamiento a la raíz (`VACUUM` simple
sí se permite). Devuelve
`{columns, rows, count, truncated}`, donde `rows` es un array JSON de objetos por
columna y `truncated` es `true` cuando existían más filas de las que permitía
`max_rows`. Los valores TEXT/BLOB se devuelven como cadenas, y las fechas tal como
están guardadas. Las columnas con el mismo nombre (`SELECT * FROM a JOIN b …`)
vuelven como `id`, `id_2`, ….

| Argumento | Tipo | Requerido | Default | Descripción |
|-----------|------|:---:|---------|-------------|
| `db` | string | sí | — | Ruta de la base de datos relativa a la raíz. Debe existir. |
| `sql` | string | sí | — | La sentencia; usa marcadores `?` para los valores. |
| `args` | any[] | no | ninguno | Parámetros posicionales enlazados a los marcadores `?`, en orden. |
| `max_rows` | number | no | `1000` | Tope de filas devueltas; `0` es ilimitado. |
| `timeout_seconds` | number | no | `30` | Timeout por llamada. Máx `600`. |

**`execute`** — ejecuta una sentencia de escritura (`INSERT`/`UPDATE`/`DELETE`, DDL
como `CREATE`/`DROP`/`ALTER`, etc.). Devuelve `{rows_affected, last_insert_id}`
según los reporte el driver. Si un script falla entre `BEGIN` y `COMMIT`, su
transacción abierta se deshace y el error lo indica.

| Argumento | Tipo | Requerido | Default | Descripción |
|-----------|------|:---:|---------|-------------|
| `db` | string | sí | — | Ruta de la base de datos relativa a la raíz. Debe existir. |
| `sql` | string | sí | — | La sentencia; usa marcadores `?` para los valores. |
| `args` | any[] | no | ninguno | Parámetros posicionales enlazados a los marcadores `?`, en orden. |
| `timeout_seconds` | number | no | `30` | Timeout por llamada. Máx `600`. |

**`list_tables`** — lista las tablas y vistas de usuario de una base de datos. Los
objetos internos `sqlite_*` se excluyen. Devuelve un array JSON de `{name, type}`
donde `type` es `table` o `view`, ordenado por nombre.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `db` | string | sí | Ruta de la base de datos relativa a la raíz. Debe existir. |

**`describe_table`** — describe las columnas de una tabla vía `PRAGMA table_info`.
El nombre de la tabla se valida contra el esquema antes de usarlo, así no puede ser
un vector de inyección. Devuelve `{table, columns}` donde cada columna es
`{cid, name, type, notnull, default, pk}`.

| Argumento | Tipo | Requerido | Descripción |
|-----------|------|:---:|-------------|
| `db` | string | sí | Ruta de la base de datos relativa a la raíz. Debe existir. |
| `table` | string | sí | Nombre de la tabla o vista a describir. |

**`export_csv`** — ejecuta una sentencia de lectura y vuelca sus resultados en un
archivo CSV bajo la raíz (una fila de cabecera más una fila por registro). Como
`query`, corre sobre una conexión de solo lectura (`mode=ro`), así que no puede
colarse una escritura por el argumento `sql`. Devuelve `{path, rows, columns}`.
Los directorios padre del destino se crean. El CSV se escribe en un temporal del
mismo directorio, se sincroniza y se publica con un rename solo si la exportación
termina, así que un fallo a mitad nunca toca datos preexistentes. Los archivos
nuevos son privados (`0600`); un destino existente conserva sus permisos, uno de
solo lectura se rechaza y un destino que sea symlink se escribe a través del
enlace en lugar de reemplazarlo. El directorio debe ser escribible y el destino
debe diferir de la base de datos origen.

| Argumento | Tipo | Requerido | Default | Descripción |
|-----------|------|:---:|---------|-------------|
| `db` | string | sí | — | Ruta de la base de datos relativa a la raíz. Debe existir. |
| `sql` | string | sí | — | El `SELECT` cuyas filas se exportan; usa marcadores `?` para los valores. |
| `destination` | string | sí | — | Ruta CSV destino relativa a la raíz. Debe diferir de `db`. |
| `args` | any[] | no | ninguno | Parámetros posicionales enlazados a los marcadores `?`, en orden. |
| `timeout_seconds` | number | no | `30` | Timeout por llamada. Máx `600`. |

---

### mcp-sensors

Acceso de solo lectura a los sensores y el estado del dispositivo vía
Termux:API. Todas las tools necesitan el paquete `termux-api`
(`pkg install termux-api`) más la app Android Termux:API; si falta una pieza,
el error incluye la pista de instalación. Nada del dispositivo se modifica, así
que — como `mcp-clipboard` — el servidor permite modo dev sin key en localhost
(define `DROIDMCP_SENSORS_KEY` o `DROIDMCP_API_KEY` para exigir autenticación).
La ubicación es un dato sensible: es preferible correr este servidor con key.

Las llamadas exitosas pasan el JSON de Termux:API tal cual; las fallidas
devuelven el registro completo de la ejecución (`stdout`, `stderr`,
`exit_code`, `timed_out`). Termux:API también informa algunos fallos como JSON
con código de salida 0 — `{"error": …}` cuando falta un permiso,
`{"API_ERROR": …}` cuando `termux-location` no obtiene ubicación. Esos se
devuelven como error, nombrando el permiso y dónde concederlo, en todos los
servidores que usan Termux:API (sensors, notifications, contacts, SMS y las
tools `termux_*` de `mcp-termux`). Todas las tools aceptan `timeout_seconds` (por
defecto 15 s — 30 s en `get_location` — máx 120 s).

**`get_battery`** — estado de la batería vía `termux-battery-status`. Devuelve
el JSON de la API: `health`, `percentage`, `plugged`, `status`, `temperature`,
`current`.

**`get_location`** — ubicación del dispositivo vía `termux-location`. Devuelve
el JSON de la API: `latitude`, `longitude`, `altitude`, `accuracy`, `bearing`,
`speed`, `provider`. Un fix GPS fresco puede tardar decenas de segundos en
interiores; `request: "last"` devuelve el fix cacheado de inmediato.

| Argumento | Tipo | Requerido | Default | Descripción |
|-----------|------|:---:|---------|-------------|
| `provider` | string | no | `network` | `gps`, `network` o `passive`. |
| `request` | string | no | `once` | `once` (fix fresco) o `last` (cacheado, inmediato). `updates` se rechaza: emite fixes para siempre. |
| `timeout_seconds` | number | no | `30` | Timeout por llamada. Máx `120`. |

**`get_wifi_info`** — conexión WiFi actual vía `termux-wifi-connectioninfo`.
Devuelve el JSON de la API: SSID, BSSID, IP, velocidad de enlace, RSSI,
frecuencia.

**`get_brightness`** — brillo de pantalla. Termux:API no tiene getter de brillo
(`termux-brightness` solo escribe), así que esta tool lee el proveedor de
ajustes de Android y devuelve `{brightness (0-255), auto, source}`. En
dispositivos que restringen el proveedor de ajustes, la tool devuelve un error
explicativo en lugar de adivinar.

**`get_volume`** — volumen de todos los streams de audio vía `termux-volume`.
Devuelve el array JSON de la API: `[{stream, volume, max_volume}, …]`.

**`list_sensors`** — informe de disponibilidad más inventario hardware.
Devuelve `{tools: {<tool>: {backend, available}}, hardware}` donde `hardware`
es la lista de sensores de `termux-sensor -l` cuando ese wrapper está presente
(si no, un string `hardware_error` explica su ausencia; el mapa de
disponibilidad se devuelve igualmente).

---

### mcp-notifications

Notificaciones de Android y estado de No molestar a través de Termux:API. Cada
tool necesita el paquete `termux-api` (`pkg install termux-api`) más la app
Android Termux:API; una pieza que falte aparece como una pista de instalación.
`send_notification` y `dismiss_notification` tienen efectos visibles pero no
tocan archivos ni ejecutan código arbitrario, así que — como `mcp-clipboard` —
el servidor permite modo dev sin key en localhost (define
`DROIDMCP_NOTIFICATIONS_KEY` o `DROIDMCP_API_KEY` para exigir auth). Como
publicar notificaciones es visible para el usuario, conviene ejecutar este
servidor con key fuera del desarrollo local. Cada tool acepta `timeout_seconds`
(por defecto 15s, máx. 120s).

**`send_notification`** — publica una notificación vía `termux-notification`.
Devuelve `{sent, id}`; `termux-notification` no imprime nada al tener éxito, así
que un id asignado por el sistema no se devuelve — pasa tu propio `id` para
actualizar o luego descartar la notificación.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `content` | string | sí | — | Texto del cuerpo de la notificación. |
| `title` | string | no | — | Título de la notificación. |
| `id` | string | no | — | Id estable; reúsalo para actualizar, luego pásalo a `dismiss_notification`. |
| `priority` | string | no | `default` | Uno de `min`, `low`, `default`, `high`, `max`. |
| `timeout_seconds` | number | no | `15` | Timeout por llamada. Máx. `120`. |

**`list_notifications`** — notificaciones activas vía `termux-notification-list`.
Devuelve el array JSON de la API (`id`, `tag`, `key`, `group`, `packageName`,
`title`, `content`, `when`). Requiere que el permiso de **Acceso a
Notificaciones** esté concedido a Termux:API en los ajustes de Android. Sin él la
lista sale vacía o, en algunos dispositivos, `termux-notification-list` nunca
responde; entonces la llamada agota el tiempo con un error que dice qué acceso
conceder. Desde Android 13, Android puede negar ese acceso a un Termux:API
instalado desde un archivo APK hasta que permitas los ajustes restringidos para
él (mira [Resolución de problemas](#resolución-de-problemas)).

**`dismiss_notification`** — elimina una notificación vía
`termux-notification-remove`. Toma un `id` requerido (uno pasado antes a
`send_notification`) y devuelve `{dismissed, id}`.

**`get_dnd_status`** — estado de No molestar. Termux:API no tiene getter de No
molestar, así que esto lee `global zen_mode` del proveedor de ajustes de Android
y devuelve `{dnd_enabled, mode, zen_mode, source}`, donde `mode` es `off`,
`priority_only`, `total_silence` o `alarms_only`. En dispositivos que restringen
el proveedor de ajustes la tool falla con una explicación en lugar de adivinar.

---

### mcp-contacts

Acceso de solo lectura a la agenda de Android a través de Termux:API
(`termux-contact-list`). Cada tool necesita el paquete `termux-api`
(`pkg install termux-api`) más la app Android Termux:API, con el permiso de
Contactos concedido; una pieza que falte aparece como una pista de instalación.
El comando de backend **no toma argumentos** — cada filtro (`query`, `name`,
`number`) se aplica en memoria, así que nada de lo que escriba quien llama llega
jamás a una línea de comandos. Todas las tools son de solo lectura, así que —
como `mcp-sensors` — el servidor permite modo dev sin key en localhost (define
`DROIDMCP_CONTACTS_KEY` o `DROIDMCP_API_KEY` para exigir auth). Como la agenda es
información personal, conviene ejecutar este servidor con key fuera del
desarrollo local. Las tools que llaman al backend aceptan `timeout_seconds` (por
defecto 15s, máx. 120s).

El `ContactList` de Termux:API reporta un `name` y un único `number` de teléfono
por entrada; esos son los campos que devuelve cada tool.

**`search_contacts`** — filtra la agenda. `query` coincide como subcadena sin
distinguir mayúsculas del nombre, o contra el número de teléfono ignorando
espacios, guiones, puntos y paréntesis en ambos lados. Devuelve
`{count, contacts:[{name, number}, …]}`.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `query` | string | sí | — | Texto a coincidir contra nombre o número. |
| `limit` | number | no | `50` | Máx. contactos devueltos. Acotado a `1`–`500`. |
| `timeout_seconds` | number | no | `15` | Timeout por llamada. Máx. `120`. |

**`get_contact`** — obtiene los registros completos de un contacto concreto. Pasa
`name` (exacto, sin distinguir mayúsculas) y/o `number` (formato ignorado); al
menos uno es requerido y, cuando se dan ambos, ambos deben coincidir. Devuelve
`{found, count, contacts:[…]}` — un array, ya que varias entradas pueden
compartir nombre. `found` es `false` con un array vacío cuando no hay
coincidencia (no es un error).

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `name` | string | uno de name/number | — | Nombre exacto (sin distinguir mayúsculas). |
| `number` | string | uno de name/number | — | Número exacto (formato ignorado). |
| `timeout_seconds` | number | no | `15` | Timeout por llamada. Máx. `120`. |

**`list_groups`** — stub documentado. Termux:API no expone un endpoint de grupos
de contactos, así que esto devuelve `{supported:false, groups:[], note}` en lugar
de datos inventados. Usa `search_contacts` o `export_contacts` en su lugar.

**`export_contacts`** — exporta la agenda, opcionalmente filtrada por `query`
(mismo emparejamiento que `search_contacts`), como JSON o vCard 3.0. `format` es
`json` (defecto) — devuelve `{format, count, contacts:[…]}` — o `vcard`, que
devuelve `{format, count, vcard}` donde `vcard` es texto `.vcf` listo para
guardar (cada registro `BEGIN:VCARD`/`VERSION:3.0`/`FN`/`TEL`/`END:VCARD`, con
los valores escapados según RFC 6350). Los contactos sin número omiten la línea
`TEL`.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `format` | string | no | `json` | `json` o `vcard`. |
| `query` | string | no | — | Filtro opcional; coincide contra nombre o número. |
| `timeout_seconds` | number | no | `15` | Timeout por llamada. Máx. `120`. |

---

### mcp-sms

SMS de Android a través de Termux:API (`termux-sms-list`, `termux-sms-send`).
Cada tool necesita el paquete `termux-api` (`pkg install termux-api`) más la app
Android Termux:API, con los permisos de SMS concedidos; una pieza que falte
aparece como una pista de instalación. Es el servidor de **mayor privilegio** de
Termux:API, así que **no tiene modo dev** — se niega a arrancar sin
`DROIDMCP_SMS_KEY` o `DROIDMCP_API_KEY`, porque leer mensajes expone códigos de un
solo uso y 2FA, y `send_sms` envía un mensaje real, facturable e irreversible.
Cada tool acepta `timeout_seconds` (por defecto 15s, máx. 120s).

**`list_sms`** — mensajes almacenados vía `termux-sms-list`. Devuelve el array
JSON de la API (campos como `threadid`, `type`, `read`, `number`, `received`,
`body`). Trata la salida como sensible — puede contener códigos OTP/2FA.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `type` | string | no | `all` | Buzón: `all`, `inbox`, `sent`, `draft`, `outbox`, `failed`, `queued`. |
| `limit` | number | no | `10` | Máx. mensajes devueltos. Acotado a `1`–`500`. |
| `offset` | number | no | `0` | Mensajes a saltar (paginación). |
| `timeout_seconds` | number | no | `15` | Timeout por llamada. Máx. `120`. |

**`search_sms`** — obtiene una página vía `termux-sms-list` y la filtra en
memoria. `query` coincide con el cuerpo del mensaje (subcadena sin distinguir
mayúsculas); `number` coincide con la dirección ignorando espacios, guiones y
paréntesis en ambos lados, o como texto si el remitente tiene un nombre en vez de
un número (`BBVA`). Al menos uno de `query`/`number` es requerido; cuando
se dan ambos, ambos deben coincidir. Devuelve `{count, messages:[…]}`. Los
filtros no tocan jamás una línea de comandos.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `query` | string | uno de query/number | — | Texto a coincidir en el cuerpo (sin distinguir mayúsculas). |
| `number` | string | uno de query/number | — | Dirección a coincidir (formato ignorado), o el nombre de un remitente. |
| `type` | string | no | `all` | Buzón a escanear (mismos valores que `list_sms`). |
| `limit` | number | no | `100` | Máx. mensajes escaneados/devueltos. Acotado a `1`–`500`. |
| `timeout_seconds` | number | no | `15` | Timeout por llamada. Máx. `120`. |

**`send_sms`** — envía un SMS real vía `termux-sms-send`. **Esto envía un mensaje
facturable e irreversible**, así que úsalo con intención. `number` es uno o más
destinatarios (separados por comas; cada uno son dígitos con un `+` inicial
opcional — cualquier otra cosa se rechaza; 10 como máximo por llamada, y un número
repetido recibe un solo mensaje); `text` es el cuerpo, entregado al
comando por **stdin**, nunca como argumento, así que el contenido del mensaje no
puede interpretarse como opción ni llegar a un shell. Devuelve
`{sent, recipients, sim_slot}`. Requiere el permiso `SEND_SMS` concedido a
Termux:API. Limitado por defecto a 10 llamadas por hora; cámbialo con
`DROIDMCP_SMS_RATE_LIMITS=send_sms=N/h`, o `=off`.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `number` | string | sí | — | Destinatario(s), separados por comas, 10 como máximo. Dígitos con `+` inicial opcional. |
| `text` | string | sí | — | Cuerpo del mensaje (máx. 4000 caracteres). |
| `sim_slot` | number | no | — | Ranura SIM (base 0) desde la que enviar. |
| `timeout_seconds` | number | no | `15` | Timeout por llamada. Máx. `120`. |

---

### mcp-llm-proxy

Inferencia local a través de un demonio Ollama (`pkg install ollama` y luego
`ollama serve`). Aquí no se genera nada: cada tool es una única llamada
protegida a un endpoint de Ollama, con la respuesta recortada a los campos sobre
los que un agente puede actuar.

La dirección del demonio viene de `DROIDMCP_OLLAMA_HOST` y **nunca** de un
argumento de tool, así que el modelo servido no puede redirigir sus propios
prompts. Se acepta un `host` a secas, un par `host:puerto` o una URL completa;
por defecto es `http://127.0.0.1:11434`, fijado al literal IPv4 porque bajo
Termux y proot `localhost` resuelve a menudo solo a `::1`, donde Ollama no
escucha. Al arrancar, la dirección resuelta debe ser loopback, RFC1918,
link-local o CGNAT: una dirección pública se rechaza salvo que se ponga
`DROIDMCP_LLMPROXY_ALLOW_REMOTE=1`, de modo que los prompts nunca salen de la red
por descuido. Dos comprobaciones más lo respaldan: la misma regla se reaplica a
la IP concreta en el momento de conectar (así se caza un nombre que empiece a
resolver a otro sitio con el proceso ya en marcha), y nunca se siguen redirects,
porque Go reenvía el cuerpo de la petición en un 307 y un demonio que responda
con una cabecera `Location` podría desviar cada prompt a un host que nadie ha
validado.

Se permite modo dev: el servidor no lee datos del dispositivo ni escribe nada,
aunque en un dispositivo compartido conviene poner una key porque generar consume
CPU y batería. La variable es **`DROIDMCP_LLMPROXY_KEY`** — sin separador, igual
que el binario `droidmcp-llmproxy` y no que el nombre del servidor
`mcp-llm-proxy`. Escribirla `DROIDMCP_LLM_PROXY_KEY` no da error: simplemente no
se encuentra la key y el servidor arranca sin autenticación.

El streaming está desactivado por diseño (una llamada MCP devuelve una sola
carga útil), así que `generate` responde cuando el completado está entero. La
generación en el dispositivo es lenta — segundos con un modelo de 0.5B, minutos
con los grandes — de ahí el timeout por defecto de 300s. Todas las tools aceptan
`timeout_seconds`, con tope de `900`.

**`list_models`** — los modelos que el demonio puede ejecutar realmente, vía
`GET /api/tags`. Devuelve `{count, models:[{name, size_bytes, family,
parameter_size, quantization, modified_at}]}`. Llámala primero: el argumento
`model` de las demás tools debe coincidir exactamente con uno de estos nombres
(tag incluido).

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `timeout_seconds` | number | no | `15` | Timeout por llamada. Máx. `900`. |

**`generate`** — un completado de una sola pasada vía `POST /api/generate` con
`stream: false`. Devuelve `{model, response, done_reason, prompt_eval_count,
eval_count, total_duration_ms, load_duration_ms, tokens_per_second}`. Las
opciones de sampling solo se reenvían si las defines, así que omitir
`temperature` y `num_predict` deja intactos los valores por defecto de cada
modelo en lugar de pisarlos con ceros. `format` solo acepta `json`, que fuerza
una salida JSON válida; cualquier otro valor se rechaza antes de emitir la
petición.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `model` | string | sí | — | Nombre del modelo tal cual lo reporta `list_models`. |
| `prompt` | string | sí | — | El prompt a completar. |
| `system` | string | no | — | System prompt que sustituye al integrado en el modelo. |
| `temperature` | number | no | el del modelo | Temperatura de sampling. |
| `num_predict` | number | no | el del modelo | Máximo de tokens a generar. |
| `format` | string | no | — | Solo se acepta `json`; fuerza salida JSON válida. |
| `timeout_seconds` | number | no | `300` | Timeout por llamada. Máx. `900`. |

**`embed`** — un vector de embedding vía `POST /api/embeddings`. Devuelve
`{model, dimensions, embedding}`. Usa un modelo de embeddings
(`nomic-embed-text`, `qwen3-embedding`, `mxbai-embed-large`); un modelo de chat
normalmente también responde, pero con vectores que no están pensados para
búsqueda por similitud. Pon `include_vector: false` cuando solo necesites las
dimensiones: unos miles de floats son una carga pesada para el contexto de un
agente.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `model` | string | sí | — | Modelo de embeddings tal cual lo reporta `list_models`. |
| `prompt` | string | sí | — | Texto a embeber. |
| `include_vector` | boolean | no | `true` | Ponlo a `false` para devolver solo `{model, dimensions}`. |
| `timeout_seconds` | number | no | `60` | Timeout por llamada. Máx. `900`. |

**`model_info`** — metadatos vía `POST /api/show`. Devuelve `{model, family,
families, parameter_size, quantization, context_length, capabilities}`. La
ventana de contexto se lee de la clave que Ollama reporta con el prefijo de la
arquitectura (`qwen2.context_length`, `llama.context_length`, …), así que
funciona con cualquier familia de modelos; consúltala antes de mandar un prompt
largo. Los campos crudos `modelfile`, `template`, `parameters` y `license` son
kilobytes de ruido para un agente y se omiten salvo que actives `verbose`.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `model` | string | sí | — | Nombre del modelo tal cual lo reporta `list_models`. |
| `verbose` | boolean | no | `false` | Devuelve además el modelfile, template, parameters y license crudos. |
| `timeout_seconds` | number | no | `15` | Timeout por llamada. Máx. `900`. |

---

### mcp-automation

Scripts de shell programados. `create_task` guarda un script con una expresión
cron o un intervalo, un planificador dentro del servidor lo ejecuta, y
`run_task`, `task_history` y `delete_task` lo gestionan. Las tareas solo se
ejecutan mientras el proceso del servidor está vivo, como cualquier servidor de
DroidMCP: mantenlo con `tmux` o Termux:Boot, y ejecuta `termux-wake-lock` para que
Android no suspenda la CPU entre ejecuciones. El planificador vuelve a leer el
reloj al menos cada 30 segundos, así que una ejecución que vence durante la
suspensión profunda se dispara en menos de 30 segundos tras despertar el
dispositivo (una sola vez, aunque haya dormido varios turnos). Las
ejecuciones perdidas mientras el servidor estaba apagado se saltan, como hace
cron; las tareas por intervalo conservan su fase entre reinicios.

Una tarea es código que se ejecuta más tarde sin nadie mirando, así que este
servidor está más cerrado que `mcp-termux`:

- **Sin modo dev.** Se niega a arrancar sin `DROIDMCP_AUTOMATION_KEY` o
  `DROIDMCP_API_KEY`.
- **La allowlist es obligatoria.** Se niega a arrancar sin
  `DROIDMCP_AUTOMATION_ALLOWLIST`, una lista separada por comas de nombres de
  comando (`termux-battery-status,jq`) o rutas absolutas. Los scripts no se
  ejecutan en el `sh` del sistema: un intérprete embebido compatible con
  POSIX/bash ([mvdan.cc/sh](https://github.com/mvdan/sh)) comprueba cada comando
  externo al arrancarlo — en tuberías, `$(…)`, `<(…)`, trabajos en segundo
  plano, `eval` y archivos cargados con `source` — y detiene el script en el
  primero que no esté en la lista. Los nombres se resuelven con el `PATH` del
  servidor, no con el del script, así que `PATH=/tmp/evil:$PATH` no puede
  cambiar un nombre permitido por otro binario, y una ruta absoluta debe figurar
  exactamente en la lista. Los builtins (`echo`, `printf`, `test`/`[`, `read`,
  `cd`, `export`, …) siempre funcionan.
- **Sin escritura de archivos desde el shell.** `>`, `>>` y `&>` se rechazan
  salvo hacia `/dev/null`: una redirección es invisible para la allowlist, y
  escribir en `~/.bashrc` o en `~/.termux/boot/` ejecutaría comandos arbitrarios
  más tarde. Leer con `<` funciona. Para conservar la salida, léela con
  `task_history`, o añade a propósito a la allowlist un comando como `tee`.
- **Sin variables que carguen código.** Ni el script ni `env_extra` pueden pasar a
  un comando `LD_*`, `DYLD_*`, `BASH_ENV`, `ENV`, `BASH_FUNC_*`, `SHELLOPTS` o
  `BASHOPTS`, que podrían hacer que un programa permitido ejecutara otro código.
  Los valores heredados, como el `LD_PRELOAD` que Termux define para
  `termux-exec`, pasan sin cambios. Un script puede cambiar su propio `PATH`, pero
  sus comandos reciben el del servidor.
- **Sin credenciales en el entorno.** Los scripts y sus comandos no ven las
  variables del servidor cuyo nombre parece una credencial (las que oculta
  `read_env` de `mcp-termux`), y `<` no puede leer `/proc/<pid>/environ`.
- **Ejecuciones acotadas.** Cada ejecución tiene un timeout (por defecto 60s,
  máx. 1800s) y stdout y stderr limitados a 256 KiB. Cuando se agota el tiempo,
  se borra la tarea o se apaga el servidor, su grupo de procesos recibe SIGTERM,
  y un comando que siga vivo 2 segundos después recibe SIGKILL. Los trabajos en
  segundo plano forman parte de la ejecución y se esperan dentro del mismo
  timeout.

`create_task` rechaza en el momento lo que una ejecución rechazaría después — un
error de sintaxis, un comando escrito literalmente que no está en la allowlist,
una redirección de escritura a una ruta literal, un horario que nunca se cumple,
un `cwd` que no existe — así que una errata falla al crear la tarea y no a las 3
de la mañana. Lo que solo se conoce al ejecutar el script (`$cmd`, `eval`,
`> "$archivo"`) se comprueba entonces, y el rechazo queda en el historial de la
tarea con código de salida `126`.

Las expresiones cron usan `DROIDMCP_AUTOMATION_TZ` si está definida; si no, `TZ`;
y si tampoco, la zona del propio Android (`getprop persist.sys.timezone`). Sin
ese último paso, un binario de Go en Android vería UTC. `list_tasks` informa de
la zona en uso y cada `next_run` lleva su desfase horario: compruébalo después
de crear la primera tarea.

Las tareas viven en `DROIDMCP_AUTOMATION_DB` (por defecto
`~/.droidmcp/automation-tasks.json`, modo `0600`), y las 20 ejecuciones más
recientes de cada una, con los últimos 4 KiB de salida por flujo, en un archivo
por tarea dentro del directorio `-history` que hay al lado
(`automation-tasks-history/`). Cada archivo se reescribe de forma atómica, y una
ejecución terminada solo reescribe el historial de su tarea. Un almacén de tareas
corrupto detiene el servidor al arrancar en vez de sustituirse por uno vacío:
apártalo para empezar de cero. Un archivo de historial ilegible solo pierde las
ejecuciones pasadas de esa tarea. Máximo 50 tareas.

**`create_task`** — guarda y programa un script. Da exactamente uno de `cron` o
`interval_seconds`. Cron tiene cinco campos (minuto, hora, día del mes, mes, día
de la semana) con números, nombres (`jan`, `mon`), `*`, rangos `a-b`, pasos `*/n`
o `a-b/n` y listas `a,b`; el domingo es `0` o `7`, y cuando los dos campos de día
están restringidos, un día coincide si cumple cualquiera de los dos, como en el
cron clásico. Se aceptan las macros `@hourly`, `@daily`, `@weekly`, `@monthly` y
`@yearly`. Devuelve la tarea con su `id` y `next_run`.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `script` | string | sí | — | Script de shell, máx. 16 KiB. |
| `cron` | string | uno de cron/intervalo | — | Expresión cron, p. ej. `*/15 * * * *` o `0 8 * * mon-fri`. |
| `interval_seconds` | number | uno de cron/intervalo | — | Ejecutar cada N segundos, `60`–`31622400` (366 días). La primera ejecución es un intervalo después de crearla. |
| `name` | string | no | — | Etiqueta, máx. 64 bytes. |
| `cwd` | string | no | directorio home | Directorio de trabajo absoluto; debe existir. |
| `env_extra` | object | no | — | Variables de entorno adicionales (valores string). Se rechazan `PATH` y las variables que cargan código (`LD_*`, `BASH_ENV`, …). |
| `timeout_seconds` | number | no | `60` | Timeout por ejecución. Máx. `1800`. |

Ejemplo — registrar el nivel de batería cada 15 minutos, con
`DROIDMCP_AUTOMATION_ALLOWLIST=termux-battery-status,jq`:

```json
{"name": "bateria", "cron": "*/15 * * * *", "script": "termux-battery-status | jq -r .percentage"}
```

**`list_tasks`** — todas las tareas con su script, horario, `next_run`, `running`
(hay una ejecución en curso) y `last_run` (`{trigger, started_at, exit_code,
ok}`). Devuelve `{time_zone, count, tasks:[…]}`. Sin argumentos.

**`run_task`** — ejecuta una tarea ahora y espera a que termine. Devuelve `{id,
trigger, started_at, duration_ms, exit_code, timed_out, cancelled, error, stdout,
stderr, truncated}` con hasta 256 KiB por flujo; `error` explica una ejecución que
se detuvo (un comando o una redirección rechazados). Una ejecución fallida —
salida distinta de cero, timeout, rechazo — es un resultado de error que sigue
incluyendo la ejecución. Falla si la tarea ya está en marcha; cancelar la llamada
detiene la ejecución. Queda registrada en `task_history` con trigger `manual`.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `id` | string | sí | — | Id de la tarea, de `create_task` o `list_tasks`. |

**`delete_task`** — borra una tarea y su historial; una ejecución en curso se
detiene. Devuelve `{deleted, stopped_running}`.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `id` | string | sí | — | Id de la tarea. |

**`task_history`** — las ejecuciones recientes de la tarea, de la más nueva a la
más antigua, cada una con `trigger` (`schedule` o `manual`), `started_at`,
`duration_ms`, `exit_code`, `timed_out`, `error` y los últimos 4 KiB de
stdout/stderr (`truncated` marca un flujo recortado). Se guardan las 20 más
recientes por tarea.

| Argumento | Tipo | Requerido | Defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `id` | string | sí | — | Id de la tarea. |
| `limit` | number | no | `20` | Máximo de ejecuciones devueltas. Máx. `20`. |

### mcp-calendar

Eventos de calendario en una cuenta CalDAV. Termux:API no tiene comandos de
calendario y el proveedor de calendario de Android queda fuera del alcance de
una app sin root, así que el servidor habla
[CalDAV](https://www.rfc-editor.org/rfc/rfc4791) con la cuenta con la que
sincroniza el calendario del móvil — mediante [DAVx⁵](https://www.davx5.com/) o
la app del propio proveedor. Un evento creado aquí aparece en el móvil en la
siguiente sincronización, y uno creado en el móvil se ve aquí cuando se ha
sincronizado.

**Configuración.** `DROIDMCP_CALDAV_URL` es la dirección CalDAV; a partir de
ella el servidor descubre los calendarios de la cuenta (current-user-principal y
después el calendar home). También vale una URL que ya sea el calendar home, o
un calendario concreto. Las credenciales van en `DROIDMCP_CALDAV_USERNAME` y
`DROIDMCP_CALDAV_PASSWORD` — usa una contraseña de aplicación si el proveedor la
ofrece — y nunca en la URL. Algunas direcciones:

| Proveedor | `DROIDMCP_CALDAV_URL` | Contraseña |
|-----------|-----------------------|------------|
| Nextcloud | `https://cloud.example.com/remote.php/dav` | Una contraseña de aplicación (Ajustes → Seguridad → Dispositivos y sesiones) |
| Fastmail | `https://caldav.fastmail.com/dav/` | Una contraseña de aplicación con acceso CalDAV |
| iCloud | `https://caldav.icloud.com` | Una contraseña específica de app de appleid.apple.com. iCloud guarda los calendarios de cada cuenta en su propio host (`pNN-caldav.icloud.com`); si el descubrimiento falla, usa ese host. |
| Radicale | `http://127.0.0.1:5232/` (o su dirección en la LAN) | La contraseña del usuario de Radicale |
| Baïkal | `https://dav.example.com/dav.php/` | La contraseña del usuario de Baïkal |

Google Calendar no está soportado: su CalDAV solo acepta OAuth.

```bash
export DROIDMCP_CALENDAR_KEY="$(openssl rand -base64 32)"
export DROIDMCP_CALDAV_URL=https://cloud.example.com/remote.php/dav
export DROIDMCP_CALDAV_USERNAME=alice
export DROIDMCP_CALDAV_PASSWORD='contraseña-de-aplicación'
droidmcp-calendar
```

Al arrancar, el servidor prueba la cuenta una vez y registra cuántos calendarios
encontró. Si falla — un móvil suele arrancar antes de tener red — registra un
aviso y arranca igualmente; cada tool vuelve a descubrir al llamarla. Después, la
lista de calendarios se cachea 5 minutos.

**Salvaguardas.**

- **Sin modo dev.** Por HTTP no arranca sin `DROIDMCP_CALENDAR_KEY` o
  `DROIDMCP_API_KEY`.
- **El servidor es fijo.** La dirección solo sale de `DROIDMCP_CALDAV_URL`. Los
  argumentos eligen calendarios y eventos de ese servidor; el `id` de un evento
  tiene que ser una ruta dentro de uno de los calendarios de la cuenta, así que
  una llamada no puede llegar a otro recurso del servidor.
- **La contraseña nunca viaja en claro.** Se rechaza `http` salvo que el host sea
  loopback, esté en la red local o sea una dirección CGNAT/Tailscale, y no se siguen redirecciones a otro host o
  esquema.
- **Sin actualizaciones perdidas.** `update_event` y `delete_event` envían el
  ETag del evento en `If-Match`, así que un cambio hecho en el móvil u otro
  cliente después de que la tool leyera el evento no se sobrescribe: la llamada
  falla y pide reintentar. `create_event` envía `If-None-Match: *` y nunca
  sustituye un evento existente.

**Horas.** Los argumentos aceptan RFC 3339 (`2026-12-01T10:00:00+01:00`), una
hora local sin desfase que se lee en la zona del servidor (`2026-12-01T10:00`) o
una fecha (`2026-12-01`). Los resultados van en la zona del servidor:
`DROIDMCP_CALENDAR_TZ` si está definida, si no `TZ`, si no la zona de Android;
cada resultado la indica en `time_zone`. Los eventos de día completo llevan
fechas, y `end` es su último día — un evento de dos días desde el 24 muestra
`start: 2026-12-24`, `end: 2026-12-25`. Los eventos que el servidor guarda en
una zona con nombre (`TZID`) se convierten: se entienden los nombres IANA, las
formas con prefijo que escriben algunos clientes (`/mozilla.org/…/Europe/Madrid`)
y los nombres de Windows habituales que usa Outlook; cualquier otra zona se lee
como la del servidor. Los eventos nuevos se escriben en UTC (los de día completo
como fechas); un evento modificado conserva la zona que tenía.

**Eventos recurrentes.** `list_events` y `check_availability` expanden por sí
mismos los eventos recurrentes — `RRULE`, `RDATE`, `EXDATE` y las ocurrencias
cambiadas una a una (`RECURRENCE-ID`) — así que el resultado no depende de la
expansión del servidor. Cada ocurrencia lleva el `id` de la serie y su
`recurrence_id`. Una regla tan densa que necesitaría más de 100.000 pasos para
llegar al rango (cada minuto durante años) se corta y se indica en `notes`.
`update_event` y `delete_event` actúan sobre la serie entera. Para cambiar sus
horas, da las nuevas de cualquier ocurrencia, en el día de esa ocurrencia: en una
serie de los lunes a las 10:00, `start: 2026-12-28T11:00` pasa todos los lunes a
las 11:00, también los pasados. Las ocurrencias borradas siguen borradas, y las
que se movieron una a una conservan sus propias horas. Los días de una serie, el
paso de día completo a con hora y el inicio de una regla que fija sus propias
horas (`BYHOUR`, `FREQ=HOURLY`) no se pueden cambiar aquí; la llamada falla y lo
indica.

**`list_calendars`** — los calendarios que contienen eventos, con `path`, `name`,
`description`, `color`, `read_only` y `default`, que marca dónde pone
`create_event` un evento cuando no se indica calendario. Los calendarios solo de
tareas (`VTODO`) no se listan. Devuelve `{time_zone, count, calendars}`.

**`list_events`** — los eventos que tocan un rango, ordenados por inicio.
Devuelve `{time_zone, start, end, count, truncated, events, notes}`; cada evento
tiene `id`, `calendar`, `uid`, `summary`, `description`, `location`, `start`,
`end`, `all_day`, `status` y, en una ocurrencia de una serie, `recurring` y
`recurrence_id`. `notes` enumera lo que no se pudo leer (un calendario, un
evento) sin hacer fallar la llamada.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `start` | string | no | ahora | Inicio del rango. |
| `end` | string | no | 7 días después del inicio | Fin del rango; una fecha cubre ese día entero. Rango máximo de 366 días. |
| `calendar` | string | no | todos los calendarios | Nombre o ruta de un calendario. |
| `query` | string | no | — | Deja los eventos cuyo título, descripción o lugar contienen este texto (sin distinguir mayúsculas). |
| `max_results` | number | no | `200` | Máx. `1000`. `truncated` indica si había más. |
| `timeout_seconds` | number | no | `30` | Máx. `120`. |

**`create_event`** — crea un evento. Una fecha como `start` crea un evento de día
completo; una hora crea uno con hora que termina en `end`, tras
`duration_minutes` o una hora después. Devuelve `{created, event}`, con el `id`
del evento nuevo.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `summary` | string | sí | — | Título. |
| `start` | string | sí | — | Inicio, o el primer día de un evento de día completo. |
| `end` | string | no | inicio + 1 hora, o el mismo día | Fin, o el último día de un evento de día completo. Del mismo tipo que `start`. |
| `duration_minutes` | number | no | — | Duración de un evento con hora, en vez de `end`. |
| `description` | string | no | — | Notas. |
| `location` | string | no | — | Lugar. |
| `calendar` | string | no | `DROIDMCP_CALENDAR_DEFAULT`, si no el primer calendario escribible | Nombre o ruta. Un calendario de solo lectura se rechaza. |
| `timeout_seconds` | number | no | `30` | Máx. `120`. |

```json
{"summary": "Dentista", "start": "2026-12-02T10:00", "duration_minutes": 45, "location": "Calle Mayor 1"}
```

**`update_event`** — cambia un evento por su `id`. Solo cambian los campos que se
pasan; una `description` o `location` vacía la elimina; un `start` nuevo sin más
conserva la duración del evento (en días, si es de día completo). Pasar una
fecha donde el evento tenía hora lo convierte en uno de día completo, y al
revés. Para un evento recurrente, ver *Eventos recurrentes* más arriba. Devuelve
`{updated, event}`, donde `event` es la primera ocurrencia si es una serie.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `id` | string | sí | — | Id del evento de `list_events` o `create_event`. |
| `summary` | string | no | — | Título nuevo (no puede estar vacío). |
| `start` | string | no | — | Inicio nuevo. En una serie, en el día de una de sus ocurrencias. |
| `end` | string | no | — | Fin nuevo, o último día de un evento de día completo. |
| `duration_minutes` | number | no | — | Duración nueva de un evento con hora, en vez de `end`. |
| `description` | string | no | — | Notas nuevas; vacío las elimina. |
| `location` | string | no | — | Lugar nuevo; vacío lo elimina. |
| `timeout_seconds` | number | no | `30` | Máx. `120`. |

**`delete_event`** — borra un evento (la serie entera, si es recurrente) y lo
vuelve a leer para confirmar que el servidor ya no lo tiene. Devuelve
`{deleted, verified, id, summary, calendar, series}`; `verified: false` con una
`note` significa que el borrado se aceptó pero no se pudo comprobar.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `id` | string | sí | — | Id del evento. |
| `timeout_seconds` | number | no | `30` | Máx. `120`. |

**`check_availability`** — tiempo ocupado y libre en un rango. Devuelve
`{time_zone, start, end, busy, free, free_minutes, truncated, notes}`: `busy`
contiene bloques fusionados con los eventos de cada uno, y `free` los huecos de
al menos `min_free_minutes` (500 como máximo). Un evento ocupa tiempo salvo que
esté cancelado o marcado como transparente («libre» en la mayoría de apps); los
de día completo solo lo ocupan si están marcados como ocupados
(`TRANSP:OPAQUE`), porque cumpleaños y festivos no llenan el día.

| Argumento | Tipo | Requerido | Por defecto | Descripción |
|-----------|------|:---:|---------|-------------|
| `start` | string | no | ahora | Inicio del rango. |
| `end` | string | no | 24 horas después del inicio | Fin del rango; una fecha cubre ese día entero. Rango máximo de 62 días. |
| `calendars` | string | no | todos los calendarios | Nombres o rutas separados por comas. |
| `min_free_minutes` | number | no | `30` | Hueco libre más corto que se informa, `1`–`1440`. |
| `day_start` / `day_end` | string | no | el día entero | Informa solo del tiempo libre entre estas horas del día (`HH:MM`, hora de reloj), p. ej. `09:00` y `18:00`. Hay que dar las dos. |
| `timeout_seconds` | number | no | `30` | Máx. `120`. |

```json
{"start": "2026-12-01", "end": "2026-12-05", "day_start": "09:00", "day_end": "18:00", "min_free_minutes": 60}
```

---

## Recetas

**Leer un log grande por páginas.** `read_file` se niega a bufferizar de una vez
un archivo mayor que `DROIDMCP_MAX_READ_BYTES`. Paginado: llama con `offset: 0,
length: 1000000`, luego `offset: 1000000`, y así sucesivamente; o usa
`read_file_lines` con una ventana `start`/`end` que avanza cuando quieres límites
de línea.

**Buscar y luego actuar.** Usa `search_files` con un `pattern` como `*.md` (o un
`regex`) para localizar archivos, y alimenta las rutas relativas devueltas
directamente a `read_file`, `move_file` o `delete_file`.

**Scrapear una tabla poblada por JavaScript.** Si `extract_table` no devuelve
nada porque la tabla se inyecta tras la carga, añade
`wait_selector: "table tbody tr"` para que el fetch reintente hasta que existan
filas, y vuelve a ejecutar la extracción.

**Abrir un PR de principio a fin.** `commit_file` el cambio en una rama,
`create_pr` desde ese `head` hacia `base`, opcionalmente `review_pr` con
`event: "APPROVE"`, y luego `merge_pr` con `merge_method: "squash"`.

**Inventariar la LAN.** Ejecuta `scan_network` una vez (autodetecta la subred)
para poblar el store, luego `list_devices` para ver todo y `get_device_info` con
una IP o MAC para un host concreto. `check_ports` profundiza en los puertos de un
host.

**Enviar una notificación desde un agente.** Con `mcp-termux` en marcha y
Termux:API instalado, `termux_notification` (title/content) o `termux_toast`
(text) muestran mensajes en el dispositivo; `termux_tts_speak` lee texto en voz
alta. Para un flujo gestionado — actualizar o limpiar una notificación — usa
`mcp-notifications`: `send_notification` con un `id` estable, llámalo de nuevo con
el mismo `id` para actualizar, `list_notifications` para inspeccionar lo que se
muestra y `dismiss_notification` para limpiarla. Consulta `get_dnd_status`
primero para no interrumpir No molestar.

**Miniaturizar una carpeta de medios.** `list_media` con `recursive: true`
(opcionalmente `types: ["video"]`) enumera los archivos; alimenta cada `path`
devuelto a `thumbnail`, escribiendo a un destino `thumbs/` y pasando un
`timestamp` para tomar un frame representativo de los vídeos. `get_metadata` te da
dimensiones y EXIF de cualquier archivo, y `convert_image` / `extract_audio`
manejan los cambios de formato.

**Guardar estado local en SQLite.** `open_db` de un archivo bajo la raíz,
`execute` tu `CREATE TABLE`, luego `execute` los inserts con marcadores `?` y un
array `args` (nunca formatees los valores dentro del SQL). Léelo de vuelta con
`query`, inspecciona el esquema con `list_tables` / `describe_table`, y entrega una
instantánea a otra tool con `export_csv`.

**Ejecutar una comprobación diaria.** Arranca `mcp-automation` con una allowlist
que nombre solo lo que necesita la tarea, llama a `create_task` con
`cron: "0 8 * * *"` y el script, y luego a `run_task` una vez para verla
funcionar antes de la primera ejecución programada. `list_tasks` muestra el
`next_run` (comprueba la zona horaria), y `task_history` guarda las 20
ejecuciones más recientes con su salida.

---

## Resolución de problemas

| Síntoma | Causa y solución |
|---------|------------------|
| El servidor sale de inmediato, registra `requires DROIDMCP_ROOT` | `mcp-filesystem`, `mcp-media` o `mcp-sqlite` se arrancó sin `DROIDMCP_ROOT`. Defínelo a un directorio real. |
| El servidor sale, registra `requires DROIDMCP_..._KEY or DROIDMCP_API_KEY` | `mcp-filesystem`/`mcp-termux`/`mcp-media`/`mcp-sqlite`/`mcp-github`/`mcp-sms`/`mcp-automation`/`mcp-calendar` necesitan una key. Define una; no tienen modo dev. |
| Los clientes reciben `403 forbidden host` | La cabecera `Host` de la petición no es loopback. Conéctate vía `localhost`/`127.0.0.1`/`::1`, o añade el hostname del front-end a `DROIDMCP_ALLOWED_HOSTS`. |
| El servidor sale, registra `DROIDMCP_PORT out of range` o `not a directory` | Falló la validación de configuración. El puerto debe estar en `1`–`65535`; `DROIDMCP_ROOT` debe existir y ser un directorio. |
| Los clientes reciben `401 unauthorized` | Hay una key configurada pero el cliente no envía `X-DroidMCP-Key`, o no coincide. `/healthz` está exento, así que un health check que funciona con llamadas a tools que fallan apunta a la cabecera. |
| `mcp-github` no arranca, `token validation failed` | El token falta, expiró o carece de scope. Define `GITHUB_TOKEN` (o `GITHUB_APP_TOKEN` / `GITHUB_FINE_GRAINED_TOKEN`). |
| El scraper devuelve `target is not allowed` / error de rango privado | La protección SSRF bloqueó una URL privada/loopback. Pon `DROIDMCP_SCRAPER_ALLOW_PRIVATE=1` solo si confías en el despliegue. |
| Una tool de network devuelve `not in a private network range` | El objetivo es público y `DROIDMCP_NETWORK_ALLOW_PUBLIC` está desactivado. Ponlo a `1` para permitir objetivos públicos. |
| `read_file` da error `file exceeds max read size` | El archivo es mayor que `DROIDMCP_MAX_READ_BYTES`. Paginado con `offset`/`length`, o sube el tope. |
| Los envoltorios de clipboard/termux fallan con una pista «termux-api not installed» | Instala `pkg install termux-api` y la app Termux:API, y concede sus permisos. |
| `run_command` dice que un comando `not in DROIDMCP_TERMUX_ALLOWLIST` | La allowlist no incluye ese comando. Añádelo, o pon la variable en `*` para permitir cualquier programa. |
| `mcp-termux` sale y registra `DROIDMCP_TERMUX_ALLOWLIST is not set` | La allowlist es obligatoria. Lista los programas que `run_command` puede lanzar, ponla en `*`, o desactiva `run_command` con `DROIDMCP_TERMUX_DISABLED_TOOLS=run_command`. |
| Una tool devuelve `rate limit: … retry in …` | La llamada alcanzó un tope de `DROIDMCP_<SERVER>_RATE_LIMITS`, o el 10/h incorporado del envío de SMS. Espera, o sube o quita el límite (`tool=N/unidad`, `tool=off`). |
| El servidor sale y registra `…_RATE_LIMITS names unknown tool(s)` o `want N/s, N/m, N/h, N/d or off` | Un límite nombra una tool que el servidor no tiene, o está mal escrito. El log lista los nombres válidos. |
| El servidor sale y registra `…_DISABLED_TOOLS names unknown tool(s)` | Un nombre de la lista de tools desactivadas no coincide con ninguna tool de ese servidor (suele ser un error de tipeo). El log lista los nombres válidos. |
| Tras actualizar, un cliente sigue conectando al puerto `3000` | Desde v0.4.0 cada servidor tiene su propio puerto por defecto (ver [Ejecutar varios a la vez](#inicio-rápido)). Apunta el cliente al puerto nuevo o define `DROIDMCP_PORT`. |
| Una transformación de `mcp-media` falla con una pista `ffmpeg not found` | `convert_image`/`thumbnail`/`extract_audio` necesitan ffmpeg. Ejecuta `pkg install ffmpeg`, o define `DROIDMCP_MEDIA_FFMPEG` con su ruta. |
| `mcp-sqlite` devuelve `database … does not exist; call open_db first` | Solo `open_db` crea una base de datos; `query`/`execute`/etc. requieren un archivo existente. Llama a `open_db` (o corrige la ruta). |
| `mcp-sqlite` `query` devuelve `query only runs read statements` | Se envió una sentencia de escritura a `query`. Usa `execute` para `INSERT`/`UPDATE`/`DELETE`/DDL. |
| `mcp-sensors` `get_brightness` falla con `cannot read screen brightness` | El dispositivo restringe el proveedor de ajustes de Android (Termux:API no puede leer el brillo en absoluto). Las demás tools de sensores no se ven afectadas. |
| `mcp-sensors` `get_location` agota el timeout | Un fix GPS fresco necesita vista al cielo y puede exceder el timeout. Usa `request: "last"` para el fix cacheado, `provider: "network"` para uno aproximado, o sube `timeout_seconds`. |
| `mcp-notifications` `list_notifications` devuelve un array vacío, o agota el tiempo con `did not answer within …` | Termux:API no tiene el permiso de **Acceso a Notificaciones**. Concédelo a Termux:API en los ajustes de *Acceso a notificaciones* de Android; publicar y descartar siguen funcionando sin él. |
| Al conceder a Termux:API el *Acceso a notificaciones* (u otro permiso sensible) Android responde **Ajuste restringido** / **App was denied access** | Desde Android 13 estos ajustes están restringidos para las apps instaladas abriendo un archivo APK — por ejemplo, un APK de Termux:API descargado de GitHub y abierto desde un gestor de archivos o el navegador. Abre Ajustes → Aplicaciones → Termux:API → ⋮ (arriba a la derecha) → **Permitir ajustes restringidos**, confirma con tu PIN o huella y vuelve a conceder el acceso. La opción del menú solo aparece después de que Android lo haya rechazado una vez. |
| Una tool de Termux:API falla con `Please grant the following permission to use this command: android.permission.…` | La app Termux:API no tiene ese permiso (SMS, contactos, ubicación…). Concédelo en Ajustes de Android → Aplicaciones → Termux:API → Permisos y reintenta. Si Android lo rechaza como ajuste restringido, mira la fila anterior. |
| `mcp-clipboard` `get_clipboard` devuelve texto vacío con un `note` | Desde Android 10 solo la app en primer plano puede leer el portapapeles. Pon Termux en primer plano y vuelve a leer; puede que el portapapeles no esté vacío. |
| `mcp-notifications` `get_dnd_status` falla con `cannot read Do Not Disturb state` | El dispositivo restringe el proveedor de ajustes de Android (Termux:API no tiene getter de No molestar). Las demás tools de notificaciones no se ven afectadas. |
| `mcp-llm-proxy` sale al arrancar y loguea `cannot use the configured Ollama host` | `DROIDMCP_OLLAMA_HOST` no se puede parsear, usa un esquema distinto de http/https, o apunta fuera del dispositivo/LAN. Corrige el valor, o pon `DROIDMCP_LLMPROXY_ALLOW_REMOTE=1` si el demonio remoto es intencionado. |
| Las tools de `mcp-llm-proxy` devuelven `cannot reach ollama at …` | El demonio no está corriendo o escucha en otro sitio. Arráncalo con `ollama serve`, comprueba `curl http://127.0.0.1:11434/api/tags` y apunta `DROIDMCP_OLLAMA_HOST` ahí si el puerto cambia. Bajo proot usa `127.0.0.1`, no `localhost`. |
| `mcp-llm-proxy` `generate` devuelve `did not answer in time` | El modelo es demasiado grande para el timeout. Sube `timeout_seconds` (máx. `900`), baja `num_predict`, o usa un modelo más pequeño. |
| `mcp-automation` sale, registra `requires DROIDMCP_AUTOMATION_ALLOWLIST` | La allowlist es obligatoria. Defínela con los comandos que ejecutan tus tareas, p. ej. `DROIDMCP_AUTOMATION_ALLOWLIST=termux-battery-status,jq`. |
| `mcp-automation` sale, registra `task store … is corrupt` | `DROIDMCP_AUTOMATION_DB` no es JSON válido. Aparta el archivo para empezar vacío (el servidor no lo sobrescribe), o restáuralo de una copia. |
| Una tarea falla con `command "…" is not in DROIDMCP_AUTOMATION_ALLOWLIST` | El script ejecuta un comando fuera de la allowlist (quizá dentro de `$(…)` o de una tubería). Añádelo a la allowlist y reinicia el servidor, o cambia el script. Los builtins como `echo` y `printf` no necesitan entrada. |
| Una tarea falla con `cannot redirect output to …` | Los scripts no pueden escribir archivos con `>`/`>>`. Lee la salida con `task_history`, o añade a la allowlist un comando como `tee` y escribe a través de él. |
| Una tarea cron se dispara a una hora equivocada | El servidor usa otra zona horaria. `list_tasks` muestra `time_zone`; define `DROIDMCP_AUTOMATION_TZ` (p. ej. `America/Bogota`) y reinicia. |
| Las tareas no se ejecutan con el teléfono en reposo | Android suspendió Termux. Ejecuta `termux-wake-lock` (o arranca el servidor desde Termux:Boot con un wake lock); las ejecuciones que vencieron con el servidor apagado se saltan, no se recuperan. |
| Un servidor muere con `SIGSYS: bad system call` en su primera llamada a una herramienta | El binario se compiló para `GOOS=linux` (como los releases v0.3.0): el filtro seccomp de Android mata a una app que hace una llamada al sistema que usa `os/exec`. Usa un release más nuevo, o recompila con `make build-arm64` (`GOOS=android`). |
| Las llamadas de red fallan con `lookup … on [::1]:53: … connection refused` | No se encontró ningún servidor DNS: el binario es anterior a v0.4.0, o falta `$PREFIX/etc/resolv.conf` de Termux. Actualiza, o recupera el archivo con `pkg reinstall resolv-conf`. |
| Un nombre de la LAN no resuelve (p. ej. `DROIDMCP_OLLAMA_HOST=desktop.lan`) | En Android los servidores preguntan a los resolvers públicos de `$PREFIX/etc/resolv.conf` (ver [DNS en Android](#cómo-funcionan-los-servidores)). Usa la IP del host, o pon tu router en ese archivo. |
| `scan_network` da `could not detect the local subnet` | Android 11+ oculta las interfaces de red a las apps, y el plan B del Wi-Fi necesita `termux-api` y una conexión Wi-Fi. Instálalo, conéctate o pasa `subnet` explícitamente. |
| No puedes alcanzar un servidor desde otra máquina | Es por diseño: el listener está enlazado a `127.0.0.1`. Ponle delante un proxy inverso o un reenvío de puertos, y lee [`security.md`](security.md) antes de exponerlo. |

Para cualquier cosa relacionada con seguridad — exposición, keys, TLS, el modelo
de amenazas completo — ver [`security.md`](security.md).
| `mcp-calendar` sale, registra `must use https for a server outside the local network` | `DROIDMCP_CALDAV_URL` es `http` sin cifrar hacia un host público, lo que enviaría la contraseña en claro. Usa la dirección `https` del proveedor. |
| `mcp-calendar` registra `CalDAV account not reachable yet` o las tools devuelven `CalDAV discovery … failed` | La URL, las credenciales o la red están mal. Un `401` es el usuario o la contraseña (de aplicación); un `404` suele indicar que la URL no es la raíz DAV — usa la de la [tabla de proveedores](#mcp-calendar), o la URL de un calendario. |
| `update_event`/`delete_event` dicen `the event changed on the server after it was read` | El evento se editó en otro sitio (sincronizó el móvil, otro cliente) entre la lectura y la escritura. Vuelve a listarlo y reintenta. |
| Un evento creado con `create_event` no aparece en el móvil | El móvil aún no ha sincronizado. Sincroniza la cuenta en DAVx⁵ (o en la app del proveedor) y comprueba que el calendario esté activado allí. |
| Las horas de los eventos salen desplazadas | El servidor usa otra zona horaria. Cada resultado muestra `time_zone`; define `DROIDMCP_CALENDAR_TZ` (p. ej. `Europe/Madrid`) y reinicia. |
