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
`JWT_SECRET`, `APP_PUBLIC_URL`, `FRONTEND_LOGIN_URL`, `SMTP_HOST`) не имеют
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

## Регистрация и активация

1. Лендинг забирает каталог локаций: `GET /api/v1/locations`.
2. `POST /api/v1/auth/register` — с лендинга приходят имя владельца, почта
   и название компании, размер команды и выбранные локации. Пароля в запросе
   нет: создаётся организация и владелец без пароля.
3. На почту компании уходит письмо с кнопкой «Активировать и создать пароль».
   Отправка идёт фоном, поэтому ответ на регистрацию не ждёт почтовый сервер.
   В ответе объект `activation`: `email_queued`, `expires_at`,
   `expires_in_seconds` (сколько живёт ссылка) и `resend_available_in_seconds`
   (когда можно просить письмо повторно).
4. Кнопка ведёт на backend: `GET /api/v1/auth/activate?token=...`. Backend
   подтверждает почту и редиректит (302) на `FRONTEND_CREATE_PASSWORD_URL`,
   прокидывая тот же токен: `/create-password?token=...`.
5. Страница создания пароля может показать, для кого он создаётся:
   `GET /api/v1/auth/activation/{token}` вернёт email, имя и название компании.
6. Фронтенд отправляет пароль вместе с токеном:
   `POST /api/v1/auth/set-password` `{token, password, password_confirm}`.
   Токен гасится, повторно ссылка не сработает.
7. Фронтенд ведёт пользователя на форму логина (её адрес есть в ответе,
   поле `login_url`), где он входит парой email + пароль.

Если письмо не пришло, экран «проверьте почту» может отправить его снова:
`POST /api/v1/auth/activation/resend` `{email}`. Между отправками выдерживается
`ACTIVATION_RESEND_COOLDOWN` (по умолчанию 60 секунд) — раньше приходит 429
с заголовком `Retry-After` и полем `retry_after` в теле, по нему удобно рисовать
обратный отсчёт на кнопке. Повторять можно сколько угодно раз, пока пароль
не создан. Каждая отправка выдаёт новый токен: ссылки из предыдущих писем
перестают работать, а срок жизни считается заново.

Пока пароль не создан, `POST /auth/login` отвечает 403 `password is not set`.
Просроченная или использованная ссылка активации редиректит на форму логина
с `?error=invalid_activation_token`. Срок жизни ссылки — `ACTIVATION_TTL`
(по умолчанию 48 часов).

Приглашённые админы этот путь не проходят: они задают пароль сразу при приёме
приглашения (`POST /auth/invites/{token}/accept`), их почта считается
подтверждённой, потому что ссылка пришла именно на неё.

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
| GET | `/locations` | Каталог локаций для выбора при регистрации |
| POST | `/auth/register` | Регистрация организации и владельца |
| GET | `/auth/activate?token=` | Подтверждение почты, редирект на создание пароля |
| POST | `/auth/activation/resend` | Отправить письмо активации ещё раз |
| GET | `/auth/activation/{token}` | Данные для страницы создания пароля |
| POST | `/auth/set-password` | Создать пароль по токену из письма |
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
    "company_email": "team@acme.com",
    "company_name": "Acme",
    "team_size": 12,
    "server_codes": ["almaty", "frankfurt"],
    "accepted_terms": true
  }'
```

Сумму и валюту считает backend по каталогу — с фронтенда приходят только
`server_codes`. Результат в ответе: `organization.total_amount` и
`organization.currency`. Локации в разных валютах в одном заказе смешивать
нельзя (400). Тело запроса разбирается строго: лишние поля вернут 400.
Токен в ответе не выдаётся: сначала активация и создание пароля.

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
