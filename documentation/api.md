# API Documentation - YouMeet

## Visão Geral

A API YouMeet é uma RESTful API construída em Go que permite o gerenciamento completo de agendamentos para prestadores de serviços.

## Base URL

```
http://localhost:8080
```

## Autenticação

### POST /auth/register

Registra um novo usuário no sistema.

**Request Body:**
```json
{
  "name": "João Silva",
  "email": "joao@email.com",
  "password": "senha123",
  "role": "client"
}
```

**Roles disponíveis:**
- `client` - Cliente que agenda serviços
- `company` - Empresa que oferece serviços
- `professional` - Profissional autônomo

**Response (201):**
```json
{
  "message": "Usuário criado com sucesso",
  "user": {
    "id": "uuid",
    "name": "João Silva",
    "email": "joao@email.com",
    "role": "client"
  }
}
```

### POST /auth/login

Autentica um usuário existente.

**Request Body:**
```json
{
  "email": "joao@email.com",
  "password": "senha123"
}
```

**Response (200):**
```json
{
  "token": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
  "user": {
    "id": "uuid",
    "name": "João Silva",
    "email": "joao@email.com",
    "role": "client"
  }
}
```

Use o token retornado pelo seu login nos exemplos com `$token`.

## Configurar horários de um profissional independente

Cadastre o profissional como `professional` e obtenha o ID do perfil em
`professionals.id` a partir do ID da conta (`professionals.user_id`). O perfil
deve ter `company_id` nulo. O operador cria o serviço em `services` e informa
esse ID de perfil em `independent_professional_id`. A duração é de 15 a 480
minutos, em múltiplos de 15. O preço deve estar preenchido.

Cadastre uma linha em `availabilities` para cada intervalo semanal. Informe o
dia da semana em inglês minúsculo, por exemplo, `monday`, e horários UTC no
formato `HH:MM`. Use `24:00` somente como horário final. Faça alterações de
configuração com o recebimento de agendamentos suspenso.

No PostgreSQL, use variáveis do `psql` com citação como literal SQL. Os valores
abaixo são IDs UUID já definidos pelo operador. Confira que ambas as inserções
afetaram uma linha antes de publicar o serviço.

```bash
psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -v professional_id="$professional_id" \
  -v service_id="$service_id" -v availability_id="$availability_id" <<'SQL'
BEGIN;
INSERT INTO services (id, name, duration, price, independent_professional_id)
SELECT :'service_id', 'Consulta', 30, 0, id
FROM professionals WHERE id = :'professional_id' AND company_id IS NULL;
INSERT INTO availabilities (id, professional_id, day_of_week, start_time, end_time)
SELECT :'availability_id', independent_professional_id, 'monday', '09:00', '12:00'
FROM services WHERE id = :'service_id';
COMMIT;
SQL
```

No SQLite, passe os valores separadamente e use parâmetros `?`. O exemplo usa
`sqlite3` da biblioteca padrão do Python.

```bash
python3 - "$DB_PATH" "$professional_id" "$service_id" "$availability_id" <<'PYTHON'
import sqlite3
import sys

path, professional_id, service_id, availability_id = sys.argv[1:]
with sqlite3.connect(path) as db:
    created = db.execute(
        "INSERT INTO services (id, name, duration, price, independent_professional_id) "
        "SELECT ?, ?, ?, ?, id FROM professionals WHERE id = ? AND company_id IS NULL",
        (service_id, "Consulta", 30, 0, professional_id),
    )
    if created.rowcount != 1:
        raise ValueError("Profissional independente não encontrado")
    db.execute(
        "INSERT INTO availabilities (id, professional_id, day_of_week, start_time, end_time) "
        "VALUES (?, ?, ?, ?, ?)",
        (availability_id, professional_id, "monday", "09:00", "12:00"),
    )
PYTHON
```

### Consultar horários disponíveis

O link publicado informa os dois IDs. O cliente usa o token recebido no login e
consulta uma data UTC, de hoje até o 13º dia seguinte, inclusive.

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $token" \
  "$base_url/professionals/$professional_id/services/$service_id/availability?date=$utc_date"
```

A resposta `200` inclui `professional_id`, `service_id`, `date`,
`duration_minutes` e `start_times`, uma lista ordenada de timestamps UTC.
Uma data sem horários disponíveis retorna `start_times: []`. Uma combinação
incorreta de serviço e profissional retorna `404`. O horário só é reservado
quando o agendamento é confirmado.

## Agendamentos

### POST /appointments

Envia `professional_id`, `service_id` e um `start_time` devolvido pela consulta
de disponibilidade. Envie o token de cliente no cabeçalho `Authorization`.
O servidor identifica o cliente pelo token e calcula o horário final pela
duração do serviço.

```json
{
  "professional_id": "11111111-1111-4111-8111-111111111111",
  "service_id": "22222222-2222-4222-8222-222222222222",
  "start_time": "2026-12-14T09:00:00Z"
}
```

A resposta `201` é o próprio agendamento, com `id`, `client_id`,
`professional_id`, `service_id`, `start_time`, `end_time`, `status` e
`created_at`. Um horário fora da jornada, passado ou ocupado retorna
`409 slot_unavailable`. Atualize a consulta antes de escolher outro horário.

### GET /appointments/{clientId}

Com o token do próprio cliente, retorna `200` com uma lista de agendamentos
no mesmo formato do POST. Uma lista sem agendamentos é `[]`. Um token de
outro cliente ou de outro tipo de conta recebe `403`.

## Códigos de Status

| Código | Significado |
| --- | --- |
| 200 / 201 | Consulta bem-sucedida ou recurso criado |
| 400 | Entrada inválida |
| 401 / 403 | Autenticação ou autorização insuficiente |
| 404 | Serviço indisponível para o profissional escolhido |
| 409 | Horário indisponível para agendamento |
| 500 / 503 | Falha interna ou indisponibilidade temporária |

As rotas de disponibilidade e agendamentos retornam erros com `error`,
`message` e `request_id`. Sem token válido, retornam `WWW-Authenticate: Bearer`.

## Exemplos de Uso

### Registrar um cliente
```bash
curl -X POST http://localhost:8080/auth/register \
  -H "Content-Type: application/json" \
  -d '{
    "name": "Maria Santos",
    "email": "maria@email.com",
    "password": "senha123",
    "role": "client"
  }'
```

### Fazer login
```bash
curl -X POST http://localhost:8080/auth/login \
  -H "Content-Type: application/json" \
  -d '{
    "email": "maria@email.com",
    "password": "senha123"
  }'
```

### Criar agendamento

Defina `start_time` com um valor retornado em `start_times`.

```bash
curl --fail-with-body "$base_url/appointments" \
  -H "Authorization: Bearer $token" \
  -H "Content-Type: application/json" \
  --data "{\"professional_id\":\"$professional_id\",\"service_id\":\"$service_id\",\"start_time\":\"$start_time\"}"

curl --fail-with-body "$base_url/appointments/$client_id" \
  -H "Authorization: Bearer $token"
```
