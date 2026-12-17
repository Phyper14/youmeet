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

## Serviços do profissional independente

Use o token de uma conta `professional` com um único perfil independente.

- `POST /professionals/me/services` cria um serviço e retorna `201`. Envie
  `name`, `description`, `price` e `duration_minutes`. A descrição pode ser
  vazia e o preço anunciado pode ser zero. A duração é um inteiro de 15 a 480
  minutos, em múltiplos de 15.
- `GET /professionals/me/services` retorna `200` e até 50 serviços próprios
  ordenados pelo ID. Use o UUID de `next_after` como `?after=<uuid>` na próxima
  requisição. A última página retorna `next_after: null`. Sem serviços, a
  resposta contém `items: []`.
- `PUT /professionals/me/services/{serviceId}/details` substitui `name`,
  `description` e `price` e retorna `200`. O serviço preserva o proprietário
  e a duração. IDs ausentes ou de outro profissional retornam `404`.

A API identifica o proprietário pelo token e retorna `professional_id` com
o ID do perfil. POST e PUT aceitam até 4 KiB de JSON. As respostas de sucesso
incluem `Cache-Control: no-store` e o limite de preço é 1.000.000. Antes de
habilitar essas rotas em uma instalação SQLite existente, verifique se os IDs
dos serviços próprios e dos perfis estão em formato UUID canônico. Adie a
ativação se precisar corrigir os dados.

## Configurar horários de um profissional independente

Os horários semanais do perfil se aplicam a todos os serviços do profissional.
Sem horários cadastrados, a consulta do cliente retorna `start_times: []`.
A edição pela API vem desativada. Durante a fase legada, o operador pode
provisionar horários com os agendamentos suspensos.

Cadastre uma linha em `availabilities` para cada intervalo semanal. Informe o
dia da semana em inglês minúsculo, por exemplo, `monday`, e horários UTC no
formato `HH:MM`. Use `24:00` somente como horário final. Faça alterações de
configuração com o recebimento de agendamentos suspenso.

No PostgreSQL, use o `professional_id` retornado pela API e um UUID para o
novo intervalo. Confira que a inserção afetou uma linha antes de publicar.

```bash
psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -v professional_id="$professional_id" \
  -v availability_id="$availability_id" <<'SQL'
INSERT INTO availabilities (id, professional_id, day_of_week, start_time, end_time)
SELECT :'availability_id', id, 'monday', '09:00', '12:00'
FROM professionals WHERE id = :'professional_id' AND company_id IS NULL;
SQL
```

No SQLite, passe os valores separadamente e use parâmetros `?`.

```bash
python3 - "$DB_PATH" "$professional_id" "$availability_id" <<'PYTHON'
import sqlite3
import sys

path, professional_id, availability_id = sys.argv[1:]
with sqlite3.connect(path) as db:
    created = db.execute(
        "INSERT INTO availabilities (id, professional_id, day_of_week, start_time, end_time) "
        "SELECT ?, id, ?, ?, ? FROM professionals WHERE id = ? AND company_id IS NULL",
        (availability_id, "monday", "09:00", "12:00", professional_id),
    )
    if created.rowcount != 1:
        raise ValueError("Profissional independente não encontrado")
PYTHON
```

### Editar horários semanais pela API

Com `YOUMEET_LIVE_AVAILABILITY_EDITS=true`, use o token do profissional
independente para consultar e substituir os próprios horários em
`/professionals/me/availability`. O GET retorna a revisão e os períodos
semanais em UTC. O PUT envia essa revisão e todos os períodos que devem
permanecer. Uma lista vazia fecha a semana para novas reservas. A alteração
preserva agendamentos já confirmados, mesmo fora dos novos horários.

Se outro editor tiver alterado os horários, a API retorna
`409 schedule_revision_conflict`. Consulte a semana atual antes de editar
novamente. Em caso de falha temporária ou confirmação incerta, consulte a
revisão antes de tentar de novo.

### Ativar e reverter a edição ao vivo

1. Faça backup. Verifique UUIDs canônicos no SQLite e revise os horários
   existentes. A semana deve conter até 28 períodos válidos e sem
   sobreposição. Valide a migração em uma cópia isolada com agendamentos
   existentes e mantenha a edição desativada na primeira implantação.
2. Pause novos agendamentos e alterações de horário. Aguarde as transações em
   andamento. Implante em todas as instâncias a versão que usa a mesma
   proteção transacional para agendamentos e alterações de horário.
3. Retire as versões antigas e desative os caminhos de gravação por SQL
   direto. Revogue permissões de gravação dos operadores no PostgreSQL e
   restrinja o acesso de gravação ao arquivo SQLite. Após a ativação, use o
   PUT da API também para correções de horário.
4. Verifique o esquema e a versão em todas as instâncias, e confirme as
   verificações de concorrência no SQLite e no PostgreSQL. Registre o valor
   esperado de `YOUMEET_LIVE_AVAILABILITY_EDITS` na configuração da implantação.
   Antes de retomar os agendamentos, use um profissional independente de teste
   para confirmar 404 no GET e no PUT em cada instância. Só então habilite a
   edição e confirme em cada instância que o GET desse profissional retorna
   200 com `Cache-Control: no-store`.

Para reverter, desative a edição em todas as instâncias, aguarde as
alterações em andamento e confirme novamente 404 para os dois métodos.
Mantenha a versão que usa a proteção transacional e
a tabela de controle. Se precisar voltar a uma versão antiga, pause os
agendamentos e as alterações de horário antes de retornar a ela e mantenha a
edição desativada. Horários e agendamentos confirmados continuam registrados.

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
