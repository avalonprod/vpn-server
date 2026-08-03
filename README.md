# VPN Server — backend админ-панели

Backend VPN-сервиса для команд: организации, админы с правами, пользователи и серверы.
Go + MongoDB + JWT.

## Стек

- `chi` — роутер
- `mongo-driver/v2` — MongoDB
- `golang-jwt/v5` — JWT
- `bcrypt` — хеширование паролей
- `godotenv` — чтение `.env`
- `net/smtp` (stdlib) — отправка писем

## Структура

```
Dockerfile              многоступенчатая сборка: go build -> alpine с бинарником
docker-compose.yml      разработка: api + mongo
docker-compose.prod.yml прод: только api, база внешняя
docs/openapi.yaml  OpenAPI-спецификация, вшивается в бинарник
templates/         HTML-шаблоны писем, вшиваются в бинарник
cmd/api            точка входа
internal/app       инициализация приложения (конфиг, mongo, http, graceful shutdown)
internal/config    конфиг из переменных окружения
internal/api       HTTP: роутер, middleware, хендлеры
internal/service   бизнес-логика и права
internal/store     работа с MongoDB
internal/model     модели предметной области, без тегов и типов БД
pkg/mongodb        коннектор MongoDB
pkg/mailer         отправка писем по SMTP
pkg/jwt            выпуск и разбор JWT
pkg/password       хеширование и проверка паролей
pkg/secret         генерация и хеширование одноразовых токенов
```

Внешние библиотеки живут только в `pkg` и `internal/store`. `internal/service`
не импортирует ни драйвер MongoDB, ни JWT, ни bcrypt: зависимости приходят
в него через структуру сервиса, а работа с БД идёт через типизированные методы
хранилища. Модели не знают про BSON — за преобразование отвечает `internal/store`.

## Запуск

Два compose-файла: для разработки и для прода.

| Файл | Что поднимает | Команды |
|---|---|---|
| `docker-compose.yml` | API + MongoDB | `make up`, `make down`, `make logs` |
| `docker-compose.prod.yml` | только API, база внешняя | `make prod-up`, `make prod-down`, `make prod-logs` |

### Разработка

```bash
cp .env.example .env      # задайте JWT_SECRET
make up                   # собрать образ и поднять api + mongo
```

База поднимается рядом, приложение ходит в неё по имени сервиса
(`mongodb://mongo:27017`) — `MONGO_URI` задавать не нужно. Порты меняются
через `HTTP_PORT` и `MONGO_PORT`.

Без контейнера (в docker только база):

```bash
make mongo
make run
```

### Продакшен

```bash
make prod-up
```

Разворачивается только API — MongoDB подключается снаружи, её адрес
обязательно задаётся в `MONGO_URI`. Обязательные переменные (`MONGO_URI`,
`JWT_SECRET`, `APP_PUBLIC_URL`, `FRONTEND_URL`, `SMTP_HOST`) не имеют
значений по умолчанию: если какой-то нет, compose откажется стартовать
с явным сообщением, а не поднимет сервис с полурабочей конфигурацией.
`restart: always` и ротация логов (5 файлов по 10 МБ) включены.

`docker compose` сам подхватывает `.env` из корня проекта.

Пока `SMTP_HOST` пустой, письма не отправляются, а печатаются в лог —
можно разрабатывать без почтового сервера. Указанный SMTP используется
и локально, и на бою — отдельного почтового контейнера в compose нет.

Письма уходят фоном, на всю отправку стоит таймаут `SMTP_TIMEOUT`
(по умолчанию 10 секунд), поэтому недоступный или медленный почтовый сервер
не подвешивает запросы к API.

Настройки для Google:

```
SMTP_HOST=smtp.gmail.com
SMTP_PORT=587
SMTP_USERNAME=you@yourdomain.com
SMTP_PASSWORD=<App Password, не обычный пароль аккаунта>
SMTP_FROM=you@yourdomain.com
```

Поддерживаются оба режима шифрования: порт 587 (STARTTLS) и 465 (TLS с первого
байта). Режим выбирается по порту, при необходимости задаётся явно через
`SMTP_TLS=implicit|starttls`.

Если в логах `connect: i/o timeout` — соединение не установилось, и почти
всегда это блокировка исходящего SMTP на стороне VPS-провайдера. Проверить
с той машины, где крутится сервер:

```bash
nc -vz -w 8 smtp.gmail.com 587
nc -vz -w 8 smtp.gmail.com 465
```

Если оба порта закрыты — просить хостинг разблокировать SMTP либо переходить
на почтовый сервис с HTTP API (работает через 443, его не блокируют).

## Регистрация и подтверждение почты

1. Форма регистрации отправляет `POST /api/v1/auth/register`: имя, название
   компании, размер команды, email, пароль с подтверждением и согласие
   с условиями.
2. Аккаунт создаётся сразу, в ответе приходит JWT — пользоваться системой
   можно немедленно. Рядом объект `verification`: подтверждена ли почта,
   до какого момента живёт ссылка и когда можно переотправить письмо.
3. Параллельно на почту уходит письмо с кнопкой «Активировать аккаунт»
   (шаблон — `templates/activation.html`). Фронтенд показывает окно
   «перейдите по ссылке», его можно закрыть.
4. Кнопка ведёт на `GET /api/v1/auth/verify?token=...`. Backend подтверждает
   почту, **сразу авторизует пользователя** и редиректит на `FRONTEND_URL`
   с готовым токеном: `?token=<jwt>&expires_at=<RFC3339>`. Фронтенд сохраняет
   токен, убирает его из адресной строки (`history.replaceState`) и сам решает,
   куда вести дальше. При просроченной или уже использованной ссылке — редирект
   на тот же адрес с `?error=invalid_verification_token`.
5. Если письмо не пришло: `POST /api/v1/auth/verify/resend` `{email}`.
   Пауза между отправками — `ACTIVATION_RESEND_COOLDOWN` (по умолчанию
   2 минуты), раньше приходит 429 с `Retry-After`. Каждая отправка выдаёт
   новый токен, старые ссылки перестают работать.

Ссылка из письма одноразовая: после успешного перехода она гасится, повторный
клик ведёт на форму логина с ошибкой.

**Пока почта не подтверждена**, доступно только чтение: логин, `/me`, списки
админов, пользователей и серверов. Любое создание, изменение или удаление
отдаёт 403 `email is not verified`. Текущий статус всегда есть в `/me`
в поле `verification` — по нему фронтенд решает, показывать ли окно.

Приглашённые админы подтверждение не проходят: ссылка-инвайт сама пришла
на их почту, поэтому они работают сразу после `POST /auth/invites/{token}/accept`.
Если при создании приглашения не указано имя, приглашённый обязан прислать
своё в запросе на принятие.

## Шаблон письма

Письмо активации собирается из `templates/activation.html` — файл вшивается
в бинарник через `go:embed`, отдельного тома или копирования не нужно.
Правки в шаблоне применяются после пересборки.

Доступные подстановки:

| Плейсхолдер | Значение |
|---|---|
| `{{.Name}}` | имя владельца из формы регистрации |
| `{{.OrganizationName}}` | название компании |
| `{{.ActivationURL}}` | ссылка активации на backend |
| `{{.ExpiresInHours}}` | срок жизни ссылки в часах (из `ACTIVATION_TTL`) |
| `{{.SupportEmail}}` | `SUPPORT_EMAIL`, по умолчанию `SMTP_FROM` |

Шаблон рендерится через `text/template`, а не `html/template`: последний
вырезает HTML-комментарии, вместе с ними исчезли бы условные блоки
`<!--[if mso]>` для Outlook. Подставляемые значения экранируются вручную.

## Роли и права

Ролей всего две:

| Роль | Описание |
|---|---|
| `owner` | Создаёт организацию при регистрации. Список `permissions` пустой — доступ есть ко всему, включая удаление организации. |
| `admin` | Доступы полностью определяются списком `permissions`. |

Разрешения (`permissions`):

- `manage_users` — управление пользователями
- `manage_servers` — добавление и удаление серверов
- `invite_admins` — приглашать новых админов
- `delete_admins` — удалять админов
- `manage_billing` — биллинг
- `super_admin` — доступ ко всему, кроме удаления организации

Правила:

- админ не может выдать приглашаемому доступ, которого нет у него самого;
- менять доступы админов может владелец или админ с `super_admin`;
- владельца нельзя ни удалить, ни изменить его доступы; свои доступы менять нельзя;
- удалить организацию может только владелец.

## Документация API

- Swagger UI: http://localhost:8080/docs
- Спецификация: http://localhost:8080/openapi.yaml (исходник — `docs/openapi.yaml`)

Спецификация вшита в бинарник через `go:embed`, отдельного шага генерации нет —
файл правится руками. Адрес сервера в ней относительный (`/`), поэтому
«Try it out» бьёт в тот же хост и порт, с которого открыта страница.
Для защищённых ручек нажмите **Authorize** и вставьте JWT из ответа `/auth/login`.

Тест `TestEveryRouteIsDocumented` обходит роутер и падает, если появился
эндпоинт, которого нет в `docs/openapi.yaml`.

## API

Базовый префикс: `/api/v1`. Защищённые маршруты требуют заголовок
`Authorization: Bearer <token>`.

### Публичные

| Метод | Путь | Описание |
|---|---|---|
| GET | `/locations` | Каталог локаций (для лендинга и выбора тарифа) |
| POST | `/auth/register` | Регистрация организации и владельца |
| GET | `/auth/verify?token=` | Подтверждение почты, редирект на фронтенд |
| POST | `/auth/verify/resend` | Отправить письмо подтверждения ещё раз |
| POST | `/auth/login` | Вход |
| GET | `/auth/invites/{token}` | Данные приглашения |
| POST | `/auth/invites/{token}/accept` | Принять приглашение, создать админа |
| GET | `/health` | Health-check (без префикса `/api/v1`) |

### Защищённые

| Метод | Путь | Требуемое право |
|---|---|---|
| GET | `/me` | — |
| GET | `/permissions` | — |
| GET | `/admins` | — |
| POST | `/admins/invites` | `invite_admins` |
| GET | `/admins/invites` | `invite_admins` |
| DELETE | `/admins/invites/{id}` | `invite_admins` |
| PATCH | `/admins/{id}` | owner или `super_admin` |
| DELETE | `/admins/{id}` | `delete_admins` |
| GET, POST | `/users` | `manage_users` |
| GET, PATCH, DELETE | `/users/{id}` | `manage_users` |
| GET, POST | `/servers` | `manage_servers` |
| GET, PATCH, DELETE | `/servers/{id}` | `manage_servers` |

### Примеры

Регистрация:

```bash
curl -X POST localhost:8080/api/v1/auth/register \
  -H 'Content-Type: application/json' \
  -d '{
    "name": "Roman",
    "company_name": "Acme",
    "team_size": 12,
    "email": "roman@acme.com",
    "password": "supersecret",
    "password_confirm": "supersecret",
    "accepted_terms": true
  }'
```

В ответе — JWT и объект `verification`. Тело запроса разбирается строго:
лишние поля вернут 400. Каталог локаций (`GET /api/v1/locations`) в регистрации
больше не участвует — тариф выбирается позже, при оплате.

Приглашение админа:

```bash
curl -X POST localhost:8080/api/v1/admins/invites \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "email": "admin@acme.com",
    "name": "Admin",
    "permissions": ["manage_users", "manage_servers"]
  }'
```

Роль в приглашении не указывается — приглашённый всегда становится `admin`,
а его доступы задаются списком `permissions`.

Ответ содержит `token` — его нужно передать приглашённому (ссылка вида
`/invite/<token>`). Отправка письма пока не реализована.

Принятие приглашения:

```bash
curl -X POST localhost:8080/api/v1/auth/invites/$INVITE_TOKEN/accept \
  -H 'Content-Type: application/json' \
  -d '{"password": "supersecret", "password_confirm": "supersecret", "accepted_terms": true}'
```
