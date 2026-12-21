# The One Bot

Лёгкий модульный Telegram-бот для мониторинга и управления домашними роутерами на базе **Entware** (совместим с прошивками, предоставляющими CLI `/bin/ndmc`).

Написан на **чистом Go без внешних зависимостей** — один статический бинарник, без Python, `pip` и без вмешательства в системные таблицы маршрутизации.

## Возможности (MVP)

- **🖥 Система (`/sys`)**
  - Модель, `hw_id`, имя хоста, архитектура, версия прошивки
  - Аптайм, нагрузка CPU (`ndmc show system`), Load Average, число ядер
  - Оперативная память (`MemAvailable`) и занятость диска (`/opt`)
  - Обновление карточки и перезагрузка роутера с подтверждением
- **📡 Клиенты сети (`/net`)**
  - Списки **онлайн / офлайн** с пагинацией
  - Карточка устройства: имя, IP/IPv6, MAC, сегмент, Wi-Fi (SSID, RSSI, скорость), трафик, аптайм, производитель
  - Блокировка и разблокировка доступа в интернет через `ndmc` (со строгой валидацией MAC)
  - История подключений и фоновые уведомления о новых / подключившихся / отключившихся устройствах (с debounce от ложных срабатываний)
- **Безопасность и сеть**
  - Строгая авторизация по `TG_CHAT_ID`
  - Маскирование токена в логах ошибок
  - Очистка `LD_LIBRARY_PATH` при вызове `/bin/ndmc`
  - Атомарное сохранение JSON-истории (`.tmp` → `rename`) с защитой от лишних записей на USB-флеш
  - **Автоподбор маршрута к Telegram без правки маршрутов роутера** (`TG_ROUTE_MODE=auto`):
    работает на уровне сокетов самого бота (`SO_MARK` для политик доступа / `SO_BINDTODEVICE` для `UP`-туннелей).
    Если VPN-интерфейсы меняются или переподключаются — бот сам переходит на рабочий путь.
  - Опциональный `DISABLE_IPV6=true`, `TG_FWMARK`, `TG_INTERFACES` и `TG_PROXY` (HTTP/HTTPS прокси)
  - Честный `uninstall.sh` без оставшихся бинарников, cron-заданий и правил маршрутизации

## Маршрутизация Telegram (если он заблокирован напрямую)

В отличие от скриптов, которые прописывают статические `ip route` / `ip rule` в роутер, **The One Bot** не меняет системную таблицу маршрутизации. По умолчанию включён `TG_ROUTE_MODE=auto`:

1. Если задан `TG_PROXY` — идёт через HTTP/HTTPS-прокси.
2. Иначе проверяет: заданный `TG_FWMARK` → заданные `TG_INTERFACES` → прямой доступ → все найденные политики `fwmark` (`ip -4 rule show`) → все активные туннели (`nwg*`, `opkgtun*`, `wg*`, `tun*`, ...).
3. Если связь теряется на 3 попытках `getUpdates` подряд — бот автоматически заново подбирает рабочий путь.

> **Совет для пользователей политик доступа и HydraRoute:** можно указать метку вашей политики (например, `TG_FWMARK=0xffffaaa`) — тогда при смене VPN-интерфейса внутри этой политики бот продолжит работать без перенастройки. Текущий активный маршрут отображается в `/sys`.

## Структура проекта

```text
cmd/the-one-bot/main.go          — точка входа (run, check, version)
internal/config/                 — чтение и валидация config.env
internal/ndmc/                   — обёртка /bin/ndmc + парсеры show version/system/ip hotspot
internal/telegram/               — клиент Telegram Bot API (stdlib net/http)
internal/bot/                    — интерфейс Module, роутер команд и callback-кнопок
internal/modules/system/         — модуль /sys
internal/modules/netwatch/       — модуль /net + JSON-хранилище
scripts/S98theonebot             — init-скрипт Entware
scripts/install.sh               — установщик из GitHub Releases с проверкой sha256
scripts/uninstall.sh             — полное удаление
.github/workflows/release.yml    — автосборка для mipsle/mips/arm64/armv7/amd64
```

## Установка и обновление

Выполни в терминале роутера:

```sh
opkg update && opkg install curl ca-certificates && curl -fsSL https://vldslvshvchk.github.io/The-One-Bot/install.sh | sh
```

Установщик обёрнут в `main()` (не запустится при обрыве загрузки), читает ввод напрямую из `/dev/tty`, проверяет контрольную сумму `sha256` и при повторном запуске обновляет бинарник с сохранением `config.env`.

<details>
<summary>Альтернативные способы установки</summary>

**Скачать и запустить вручную:**
```sh
curl -fsSL https://raw.githubusercontent.com/vldslvshvchk/The-One-Bot/main/scripts/install.sh -o /tmp/install.sh && sh /tmp/install.sh
```

**Без вопросов (через переменные окружения):**
```sh
TG_BOT_TOKEN='123:abc' TG_CHAT_ID='123456789' sh -c 'curl -fsSL https://vldslvshvchk.github.io/The-One-Bot/install.sh | sh'
```

*(Опционально можно добавить `TG_PROXY='http://127.0.0.1:8080'`.)*

</details>

### Управление службой

```sh
/opt/etc/init.d/S98theonebot start
/opt/etc/init.d/S98theonebot stop
/opt/etc/init.d/S98theonebot restart
/opt/etc/init.d/S98theonebot status
```

Лог: `/opt/var/log/the-one-bot.log`.

### Удаление

```sh
sh /opt/the-one-bot/uninstall.sh
```

Можно выбрать удаление только бинарника/службы или полное удаление вместе с `config.env` и `data/` (или сразу передать `--purge`).

## Локальная сборка и тесты (Go 1.23+)

```sh
make vet test
make build-all
```

## Добавление нового модуля

Создай пакет в `internal/modules/<name>/`, реализуй интерфейс `bot.Module` (`Name`, `Title`, `Commands`, `Start`, `HandleCommand`, `HandleCallback`) и зарегистрируй его в `cmd/the-one-bot/main.go`.

## Отказ от ответственности

Это независимый неофициальный проект с открытым исходным кодом. Он не связан с производителями сетевого оборудования и не поддерживается ими. Все упомянутые товарные знаки и названия систем принадлежат их правообладателям и используются исключительно для обозначения технической совместимости.
