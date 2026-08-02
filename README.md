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
Dockerfile         многоступенчатая сборка: go build -> alpine с бинарником
docker-compose.yml api + mongo
cmd/api            точка входа
internal/app       инициализация приложения (конфиг, mongo, http, graceful shutdown)
internal/config    конфиг из переменных окружения
internal/api       HTTP: роутер, middleware, хендлеры
internal/service   бизнес-логика и права
internal/store     работа с MongoDB
internal/model     модели
pkg/mongodb        коннектор MongoDB
pkg/mailer         отправка писем по SMTP
```

## Запуск

Всё в docker (так же запускается на проде):

```bash
cp .env.example .env      # задайте JWT_SECRET и остальные переменные
make up                   # собрать образ и поднять api + mongo
make logs                 # логи приложения
make down                 # остановить
```

`docker compose` сам подхватывает `.env` из корня проекта. Внутри сети compose
приложение ходит в базу по имени сервиса (`mongodb://mongo:27017`), наружу
торчит только порт API — его можно поменять через `HTTP_PORT`.

Локально без контейнера (нужна только база):

```bash
make mongo
make run
```

Пока `SMTP_HOST` пустой, письма не отправляются, а печатаются в лог —
можно разрабатывать без почтового сервера. Указанный SMTP используется
и локально, и на бою — отдельного почтового контейнера в compose нет.

Настройки для Google:

```
SMTP_HOST=smtp.gmail.com
SMTP_PORT=587
SMTP_USERNAME=you@yourdomain.com
SMTP_PASSWORD=<App Password, не обычный пароль аккаунта>
SMTP_FROM=you@yourdomain.com
```

## Регистрация и активация

1. Фронтенд забирает каталог локаций: `GET /api/v1/locations`.
2. `POST /api/v1/auth/register` — создаётся организация и владелец.
   Пароль владельца backend генерирует сам, в запросе его нет.
3. На почту компании уходит письмо: логин, пароль и кнопка «Активировать аккаунт».
4. Кнопка ведёт на backend: `GET /api/v1/auth/activate?token=...`.
5. Backend подтверждает почту и редиректит (302) на `FRONTEND_LOGIN_URL`:
   `?activated=1` при успехе, `?error=invalid_activation_token` при просроченной
   или уже использованной ссылке.
6. До подтверждения почты `POST /auth/login` отвечает 403 `email is not verified`.

Ссылка активации одноразовая, живёт `ACTIVATION_TTL` (по умолчанию 48 часов).
Приглашённые админы активацию не проходят: ссылка-инвайт сама пришла на их почту.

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

## API

Базовый префикс: `/api/v1`. Защищённые маршруты требуют заголовок
`Authorization: Bearer <token>`.

### Публичные

| Метод | Путь | Описание |
|---|---|---|
| GET | `/locations` | Каталог локаций для выбора при регистрации |
| POST | `/auth/register` | Регистрация организации и владельца |
| GET | `/auth/activate?token=` | Подтверждение почты, редиректит на фронтенд |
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
    "total_amount": 12,
    "accepted_terms": true
  }'
```

`total_amount` — необязательное поле: сумму считает backend по каталогу,
а присланное значение только сверяется (при расхождении — 400). Токен в ответе
не выдаётся, сначала нужно подтвердить почту.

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
