# Подключение mcp-ozon-readonly (запись `pg-ozon`) на Windows-сервере — инструкция для агента arm-ai

| Поле | Значение |
|---|---|
| Автор | Mac-сторона (ilkoid), по итогам проверки репо `mini-mcp` 03.12.2026 |
| Адресат | агент проекта `arm-ai` на Windows-сервере (та сторона, что писала сводку от 2026-12-03) |
| Статус | готово к выполнению; всё, что можно было сделать из репозитория, сделано и проверено |
| Цель | рабочий MCP-доступ агента arm-ai к Ozon-витринам `ozon_data_prod` (≈80 таблиц `raw.*` + 6 `analytics.*`) |

---

## 1. Что уже сделано и проверено на Mac-стороне (не перепроверять)

1. **Бинарь `C:\Users\Public\bin\mcp-ozon-readonly.exe` (собран 25.11.2026) актуален.**
   Единственный коммит, меняющий код Ozon-сервера и общие пакеты (`cmd/mcp-ozon-readonly`,
   `internal/pg`, `internal/anon`, `internal/result`) — `9fadd87` от 25.11 13:51.
   Все коммиты после него касаются только `mcp-websearch` и `.gitignore`.
   Пересборка и доставка бинаря НЕ нужны.
2. **Гейт на HEAD зелёный** (03.12): `go vet` + `go test ./...` без ошибок, кросс-сборка
   `GOOS=windows` чистая, локальный selftest против `ozon_data_test` — PASS
   (RO-транзакция, кап строк, гарды анонимизации, клиентский запрет записи).
3. **Флаги бинаря сверены с планом из вашей сводки**: `--database`, `--user`
   (по умолчанию `arm_ai_ro`), `--password-env` (по умолчанию `PG_USER_PWD`),
   `--anon-config` (обязателен, fail-closed), `--statement-timeout`, `--query-timeout`.
4. **Обёртка `mcp-ozon-readonly-run-vps.cmd` сверена**: бинарь из `%PUBLIC%\bin`,
   секреты по умолчанию `E:\ARM_AI\.config\mcp-ozon-readonly\env.cmd`
   (переопределяются переменной `MCP_OZON_SECRETS`), `PGHOST`/`PGPORT` по умолчанию
   `10.120.24.155:5432`.

## 2. Ключевое решение: НИКАКИХ новых файлов с секретами

Схема из сводки (копия `env.cmd` + копия `anonymize.yaml` в новый каталог
`.config\mcp-ozon-readonly\`) **отменена** в пользу схемы без копий:

- **пароль** — обёртка берёт его из УЖЕ существующего
  `E:\ARM_AI\.config\mcp-pg-readonly\env.cmd` (там живёт `PG_USER_PWD` для роли
  `arm_ai_ro`; это та же роль и тот же пароль, что у записи `pg-anon`);
- **правила маскирования** — `--anon-config` указывает на УЖЕ существующий общий
  `E:\ARM_AI\.config\mcp-pg-readonly\anonymize.yaml`
  (решение владельца 2026-11-10: один словарь маскирует все серверы).

Обоснование: каждое копирование секрета — новое место утечки и рассинхрон при
ротации пароля. Каталог `.config\mcp-ozon-readonly` создавать **не нужно**.

## 3. Шаги (все — на Windows-сервере)

### Шаг 1. Развернуть обёртку (1 файл, секрета нет)

```cmd
gh api repos/ilkoid/mini-mcp/contents/mcp-ozon-readonly-run-vps.cmd -H "Accept: application/vnd.github.raw" > C:\Users\Public\bin\mcp-ozon-readonly-run.cmd
```

Файл придёт с LF — для этого простого `.cmd` допустимо (правило репо cross-platform:
cmd.exe переваривает LF в простых обёртках). Содержимое обёртки — только пути,
читать и цитировать свободно.

### Шаг 2. Проверить наличие парольной переменной БЕЗ вывода значения

```cmd
findstr /B /C:"set PG_USER_PWD" E:\ARM_AI\.config\mcp-pg-readonly\env.cmd >nul && echo PG_USER_PWD: present || echo PG_USER_PWD: MISSING
```

Ожидаемо: `present`. Если `MISSING` — стоп и эскалация (раздел 5); пароль не искать.

### Шаг 3. Добавить запись `pg-ozon` в `E:\ARM_AI\.zcode\config.json`

Сначала копия:

```cmd
copy E:\ARM_AI\.zcode\config.json E:\ARM_AI\.zcode\config.json.bak-20261203
```

Затем вставить объект внутрь `"mcp": { … }` рядом с `pg-anon`:

```json
"pg-ozon": {
  "type": "stdio",
  "command": "C:/Users/Public/bin/mcp-ozon-readonly-run.cmd",
  "args": ["--database", "ozon_data_prod",
           "--user", "arm_ai_ro",
           "--password-env", "PG_USER_PWD",
           "--anon-config", "E:/ARM_AI/.config/mcp-pg-readonly/anonymize.yaml",
           "--statement-timeout", "10m",
           "--query-timeout", "12m"],
  "timeoutMs": 800000,
  "env": {
    "PGHOST": "10.120.24.155",
    "PGPORT": "5432",
    "MCP_OZON_SECRETS": "E:\\ARM_AI\\.config\\mcp-pg-readonly\\env.cmd"
  }
}
```

Таймауты зеркалят прод-паттерн `pg-anon` (10m < 12m < 800000 мс — слой
statement < call < client). После правки — обязательно валидация:

```cmd
E:/ARM_AI/venv-arm-ai/Scripts/python.exe -m json.tool E:\ARM_AI\.zcode\config.json >nul && echo JSON OK
```

Битый `config.json` уронит ВСЕ 8 серверов — проверку не пропускать.

### Шаг 4. Selftest (в БД не пишется ничего)

В окне cmd, двумя строками:

```cmd
set MCP_OZON_SECRETS=E:\ARM_AI\.config\mcp-pg-readonly\env.cmd
C:\Users\Public\bin\mcp-ozon-readonly-run.cmd --selftest --database ozon_data_prod --anon-config E:\ARM_AI\.config\mcp-pg-readonly\anonymize.yaml
```

(после `set` — без хвостового пробела; `PGHOST`/`PGPORT` обёртка подставит сама)
Ожидание: серия `ok: …` и финальное `selftest: PASS`. Число правил в строке
`anonymizer: N rule(s)` в отчёте называть можно; сами правила — нет.

### Шаг 5. Пересоздать сессию ZCode и смоук

- Серверы читаются при старте сессии — пересоздать сессию после правки конфига.
- Смоук: `ozon_list_tables` → ожидание ≈86 таблиц в `raw.*` и `analytics.*`
  (префикс `ozon_`); затем `ozon_describe_table` на `raw.ozon_catalog`.
- Диагностика грантов через `ozon_readonly_query`:

```sql
SELECT table_schema, count(*) AS tables
FROM information_schema.role_table_grants
WHERE grantee = current_user
GROUP BY 1 ORDER BY 1
```

Норма — ЛЮБОЕ из двух: (а) строки по `raw` (~80) и `analytics` (~6); (б) пустой
результат при том, что `ozon_list_tables` показывает таблицы (если `arm_ai_ro` —
владелец таблиц poncho-oz, права владельца в grants-каталоге не отображаются).
Патология: пусто И `list_tables` пуст → грантов нет → раздел 5.

## 4. Гигиена секретов — жёсткие правила (главное требование владельца)

1. **Никогда не выводить и не пересказывать ЗНАЧЕНИЯ секретов**: не `type` и не
   `more` для `env.cmd` / `anonymize.yaml`, не `echo %PG_USER_PWD%`, не копировать
   значения в чат, лог, коммит, отчёт, тикет. Пароль и словарь маскирования
   существуют только внутри файлов `.config` — эта схема новых файлов не создаёт;
   не создавай их и «на всякий случай».
2. **anonymize.yaml**: докладывать только количество правил. Ключевые слова внутри —
   секрет того же класса, что пароль.
3. **Проверки — только формой «переменная определена?»** (шаг 2: `findstr … >nul`),
   без печати значений.
4. **В коммит** (arm-ai / mini-mcp) — только пути, имена переменных и плейсхолдеры.
   `env*.cmd` и `anonymize*.yaml` не коммитить никогда.
5. **Тексты ошибок и логи сервера цитировать можно** — секретов там нет
   (ошибки маскируются самим сервером).
6. **Не импровизировать при сбоях**: не убирать `--anon-config`, не подключать
   другую роль, не ходить в БД мимо MCP, не использовать админ-пароли. Максимум
   три содержательно разных попытки, затем стоп и эскалация (правило 5 arm-ai).

## 5. Эскалация (только если шаг 4/5 упал)

- **selftest FAIL на grants / SELECT** → на `ozon_data_prod` нет грантов для
  `arm_ai_ro`. Лечение — `mini-mcp/role-bootstrap-ozon.sql`, но для него нужны
  postgres-права на `10.120.24.155`, которых нет ни у тебя, ни у MCP-контура.
  Это задача владельца — в отчёте дать ссылку на этот файл и текст ошибки.
  Команда для владельца (с машины, имеющей доступ к `10.120.24.155`, пароль
  postgres и ДЕЙСТВУЮЩИЙ пароль `arm_ai_ro`):

  ```bash
  PGPASSWORD="$PG_ADMIN_PWD" psql -h 10.120.24.155 -U postgres -d ozon_data_prod \
    -v pwd="<действующий_пароль_arm_ai_ro>" -v ON_ERROR_STOP=1 \
    -f mini-mcp/role-bootstrap-ozon.sql
  ```

  Скрипт идемпотентен; учти: `ALTER ROLE arm_ai_ro PASSWORD :'pwd'` перезапишет
  пароль роли переданным значением.

- **`PG_USER_PWD: MISSING`, connect refused и т.п.** — описать симптом текстом
  ошибки, стоп.

## 6. Откат

Убрать запись `pg-ozon` из `config.json` (с валидацией JSON), удалить
`C:\Users\Public\bin\mcp-ozon-readonly-run.cmd`. Больше ничего не менялось:
новых секретов нет, БД не трогалась, бинарь не менялся.

## 7. Отчёт

По правилу 7 arm-ai: `docs/findings/2026-12-DD_pg-ozon-connect_wsl.md` с
шапкой-атрибуцией. В отчёте: статус шагов 1–5, число правил маскировщика,
итог selftest и смоука — БЕЗ значений секретов.
