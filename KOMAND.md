# Evolution GO: versão Komand

Fork da [Evolution GO](https://github.com/evolution-foundation/evolution-go) 0.7.2 usado pela plataforma Komand Pro para o WhatsApp.
Branch de trabalho: `komand-fix-list`. A `main` deste repositório espelha o upstream.

| | |
|---|---|
| Base | evolution-go 0.7.2 (`9337afc`) |
| whatsmeow | cópia local em `whatsmeow-lib/`, base `b572e5bcb92b` (30/06/2026), com os ajustes dos itens 1, 8 e 10 |
| Versão do fork | arquivo `VERSION` (hoje `0.7.2-komand8`) |
| Implantação | Easypanel, serviço Compose do repositório `evolution-go-easypanel` (privado): constrói esta branch |

> Este arquivo é o registro do que funciona e do que mudou. **Atualize a tabela de status e o registro de mudanças a cada alteração.**

## O que funciona (estado em 27/10/2026)

| Função | Estado | Como foi conferido |
|---|---|---|
| Texto, imagem, vídeo, áudio, documento | Em uso | Operação diária da plataforma |
| **Lista** (`POST /send/list`) | **Funcionando** | Aparece no celular e no WhatsApp Web; o toque volta pelo webhook (`selectedRowID`). Corrigido no commit `8b441ef` |
| **Botões de resposta** (`POST /send/button`, até 3) | **Funcionando** (implantado e testado em 28/10: aparecem, o toque volta citando a pergunta) | Em 28/10 o WhatsApp recusava o `ButtonsMessage` com `server returned error 405` (upstream #170). Agora sai como `InteractiveMessage` native_flow `quick_reply` com o `<biz>` completo; o toque deve voltar como `InteractiveResponseMessage` (`paramsJSON` com o `id`) |
| **Citação com texto** (`quoted.messageId` + `text` + `fromMe`) | **Funcionando** | Resposta citando enviada pela plataforma; o cliente vê a citação com o texto. Commit `0b5da70` |
| Enquete (`POST /send/poll`) | Envio funciona | A enquete aparece. A leitura do voto é um bug conhecido do upstream (`Failed to decrypt vote`, issue #219): **não resolvido** |
| **Reconexão depois de queda** | **Refeita (komand8), testada contra um servidor falso; falta o teste com número real** | Ver item 9. Antes havia uma única tentativa por queda, e `/instance/reconnect` recusava justamente a instância caída |
| **Reconexão ao reiniciar o servidor** | **Funcionando** | `CONNECT_ON_STARTUP=true` no compose. Desde a komand8 sobe toda instância com aparelho pareado, inclusive a que estava caída quando o servidor parou |
| **ACK de `<status>`** | **Correção preparada, aguardando build e teste real** | Backport de `tulir/whatsmeow@a238105488` para evitar `<stream:error><ack class="status" .../>` a cada ~50 min e mensagens presas antes do webhook. Incidente Old Barber em 06/11; validar com mensagem recebida e conexão estável por mais de 50 min. |
| Pedido de histórico (`POST /chat/history-sync`, "Carregar mensagens anteriores") | Corrigido e implantado, **aguardando teste** | Commit `40102eb`. O teste anterior falhou com `no signal session established`; ainda não repetido |
| Webhook | Funcionando | A URL precisa de `?secret=...`; sem ele a plataforma responde 401. Eventos usados: `MESSAGE`, `CONNECTION`, `QRCODE`, `READ_RECEIPT`, `HISTORY_SYNC` |
| Foto de perfil (`POST /user/avatar`) | Funcionando | Enviar o JID (`5534...@s.whatsapp.net`). Com o número puro e 9º dígito a chamada travava |
| Agenda de contatos (`GET /user/contacts`) | Funcionando | Traz nome salvo, nome do perfil e nome comercial (~2.800 contatos na instância principal) |
| **`@lid` → número** (`POST /user/lid-to-pn`) | **Funcionando** | Rota nossa: recebe `{"lids":[...]}` e devolve os números que o mapa da whatsmeow conhece (só os mapeados). Teste em 28/10: 135 de 135 `@lid` de uma instância ganharam número; com o nome da agenda e do CRM, a plataforma deixou só 1 `@lid` sem número e 32 de 154 contatos sem nome |
| `@lid` | Resolvido na GO | O webhook traz `SenderAlt`/`RecipientAlt`; medido em 27/10: nenhum contato sem número nesta instância. A API só expõe número → LID (`/user/info`, `/user/check`), não o inverso |
| Carrossel, Pix, localização, contato, reação, editar, apagar, presença, etiquetas | Rotas existem | Ainda não usadas nem testadas por nós |
| Fixar, arquivar, silenciar conversa | Não funciona | O próprio upstream marca como `TODO: not working` |

## O que mudamos em relação ao upstream

1. **`whatsmeow-lib/send.go`** (commit `8b441ef`)
   - O nó `<biz><list v="2" type="…"/>` passa a sair com `type="product_list"`, mais os atributos `actual_actors`, `host_storage`, `privacy_mode_ts` e o nó `<quality_control source_type="third_party">`, igual ao cliente oficial (referência: tulir/whatsmeow#1235).
   - Respostas de botão/lista (`ButtonsResponseMessage`, `ListResponseMessage`) deixam de levar `<biz>` (o servidor devolvia erro 479; tulir/whatsmeow#1221).
   - `hasBizNode`: se quem chama já mandou o próprio `<biz>` (os botões da GO), a biblioteca não põe outro.
2. **`pkg/sendMessage/service/send_service.go`**
   - `SendList` manda a `ListMessage` sem o embrulho `DocumentWithCaptionMessage` e sem `<bot>`. Com o formato antigo a API devolvia 200, mas a lista não aparecia (issues #59, #170, #204 do upstream).
   - `SendButton` (só botões de resposta): `InteractiveMessage` native_flow `quick_reply` no topo, sem `DocumentWithCaptionMessage`, sem `<bot>` e sem cabeçalho de mídia, com o `<biz actual_actors host_storage privacy_mode_ts>` + `<interactive native_flow v=1><native_flow v=9 name=mixed/>` + `<quality_control>` (função `komandReplyBizNode`, formato da tulir/whatsmeow#1235 e do fork itsliaaa/baileys). Pix e botões de link/copiar/ligar ficaram como estavam.
   - `QuotedStruct` ganha `text` e `fromMe`; a citação usa o texto e preenche o autor (nosso JID se `fromMe`, senão o do destinatário). Antes a citação chegava vazia (commit `0b5da70`).
3. **`pkg/user/`** (`service`, `handler`) e **`pkg/routes/routes.go`**: rota nova `POST /user/lid-to-pn` (`{"lids": ["123@lid", ...]}` até 500 → `{"data": {"123@lid": "5534...@s.whatsapp.net"}}`). Usa `Store.LIDs.GetPNForLID`; só devolve os mapeados.
4. **`pkg/chat/service/chat_service.go`** (commit `40102eb`): `HistorySyncRequest` usa `SendPeerMessage` (pedido para o próprio celular), não para o chat do contato (upstream #150).
5. **`Dockerfile`** copia `whatsmeow-lib` antes do `go mod download`; **`go.mod`** tem `replace go.mau.fi/whatsmeow => ./whatsmeow-lib`.
6. **Vazamento de conexões do Postgres** (`pkg/whatsmeow/service/store_container.go`, `whatsmeow.go`): `StartClient` chamava `sqlstore.New` a cada (re)conexão e nunca fechava o `*sql.DB`, então cada volta de reconexão vazava um pool inteiro até o Postgres da GO recusar com `too many clients already` (incidente de 28-29/10/2026: uma instância órfã reiniciando a cada ~30 s derrubou o banco e uma instância de produção ficou 15 h parada). Agora existe UM container compartilhado, criado na primeira vez, com pool limitado (20 abertas, 5 ociosas, ociosa fecha em 1 min). Em falha de criação o pool é fechado e o erro não é memorizado (a próxima tentativa refaz). Upstream tem PRs abertos parecidos (#194, #206, #200, #178), nenhum mergeado; issues #106, #109, #112, #118, #165, #175, #215.
7. **Instância nunca pareada não reinicia sozinha** (`whatsmeow.go`): quando o ciclo de QR termina, o `StartClient` encerra. Só um novo pedido de QR (ou de código) sobe a instância de novo. Desde a komand8 isso vale também para quem foi removido no celular.
8. **ACK de status no whatsmeow local** (`whatsmeow-lib/client.go`, `message.go`, `types/message.go`): backport do commit upstream `a238105488` (20/07/2026). A biblioteca antiga não registrava o nó `<status>`; o servidor cobrava o ACK depois de ~50 min e fechava o stream, enquanto mensagens de cliente podiam ficar presas antes de chegar ao webhook. O handler reconhece o nó e confirma status comum; status de newsletter segue para o tratamento de mensagem em texto. Mantém os ajustes locais de lista e botão.
9. **Reconexão refeita** (`pkg/whatsmeow/service/lifecycle.go`, `whatsmeow.go`, `pkg/instance/service/instance_service.go`; komand8). O que causava número parado:
   - Cada queda destruía o cliente e criava outro, com **uma** tentativa. Se ela falhasse, ninguém tentava de novo.
   - O cliente morto continuava registrado: `/instance/connect` achava que estava rodando e `/instance/reconnect` respondia `client disconnected`.
   - Pedidos simultâneos (várias mensagens na fila) abriam várias conexões do mesmo aparelho, e o WhatsApp derruba as repetidas (`replaced`).
   - Os mapas de clientes eram alterados por várias goroutines sem trava (`concurrent map writes` derruba o processo inteiro).

   Como ficou: quem religa é a própria whatsmeow (`EnableAutoReconnect`), com o mesmo cliente e espera crescente, até conseguir; um liga/desliga por vez em cada instância; mapas com trava (`pkg/syncmap`, do fork us-aitech/toreva-go `f9ba22fe`); `/instance/reconnect` e `/instance/connect` religam o que estiver caído e o primeiro responde erro se não houver aparelho pareado; o início sobe todos os pareados; o webhook `Disconnected` só sai se a queda passar de 5 s; `LoggedOut` sai uma vez, com o código do WhatsApp. `/instance/logout` vale também com a instância caída (antes respondia erro): tenta voltar por 5 s para tirar o aparelho da lista do celular e, se não der, apaga só aqui. `StreamReplaced` e `ClientOutdated` não religam sozinhos (outra conexão assumiu, ou a versão precisa ser buscada de novo): avisam a plataforma, que pede `/instance/reconnect`.
10. **Reconexão na whatsmeow local** (`whatsmeow-lib/`). Do upstream: fila de avisos por conexão (`4fa3462310`, `28bfe537ea`, `b85641fbe1`), nova tentativa quando o servidor não responde ao aperto de mão (`2fc844fe16`) e queda por falta de resposta (`3d913f0ec9`). Nossos, marcados com `Komand:` no código: a espera continua crescendo se o servidor aceita e derruba logo em seguida (sem isso, 97 logins em 10 s no teste); o "não religue" já recebido é respeitado mesmo com espera zero; a fila só fecha depois do último aviso decifrado; e nova tentativa se a reconexão logo após o pareamento (515) falhar.
11. **Limite do WhatsApp para iniciar conversas** (komand9). O WhatsApp limita números ligados por QR Code ou código quando acha que iniciam conversas demais: aceita a mensagem e não entrega a quem nunca escreveu (tulir/whatsmeow#1197). Nenhuma biblioteca contorna.
   - `pkg/whatsmeow/service/whatsmeow.go`: o aviso (`NotifyAccountReachoutTimelock`), antes ignorado, vira o webhook `ReachoutTimelock` (assinatura `CONNECTION`) com `active`, `type` e `endsAt` (segundos).
   - `whatsmeow-lib/send.go` (upstream `4f8f64e0dd`): conversa individual sempre vai pelo LID, com o telefone em `peer_recipient_pn`. Nosso, marcado com `Komand:`: falha ao buscar o telefone não vira falha do envio.
   - `whatsmeow-lib/message.go` (upstream `ad9cc5cbdf`): os tokens de conversa que vêm no histórico são guardados pelo LID.

## Implantação

1. O repositório `evolution-go-easypanel` tem um `docker-compose.yml` com `build.context` apontando para `…/evolution-go.git#komand-fix-list`.
2. No Easypanel: serviço `evolution-go` → **Deploy**. O primeiro build leva ~2 minutos (compila a GO); com a imagem já pronta, 7 segundos.
3. Variáveis relevantes (no compose): `CONNECT_ON_STARTUP: "true"`, `DATABASE_SAVE_MESSAGES: "false"`. Segredos (`GLOBAL_API_KEY`, `POSTGRES_PASSWORD`) ficam só no painel do Easypanel, nunca neste repositório.

## Como atualizar com o upstream

```bash
git remote add upstream https://github.com/evolution-foundation/evolution-go.git
git fetch upstream
git checkout komand-fix-list
git merge upstream/main     # resolver conflitos mantendo os itens 1 a 4 acima
```

- Se o upstream trocar a versão da whatsmeow no `go.mod`, baixe essa versão para `whatsmeow-lib/` e reaplique o item 1 (funções `getButtonTypeFromMessage`, `getButtonAttributes`, `hasBizNode` e o bloco que monta o `<biz>`).
- Se o upstream corrigir lista, citação ou histórico, prefira a versão dele e remova o ajuste daqui.

## Cuidados e pendências

- **Compilação e testes locais:** precisam de compilador C (pacote webp); dá para usar o Docker:
  ```bash
  docker run --rm -v "$PWD:/src" -w /src golang:1.25.0-bookworm sh -c \
    "apt-get update && apt-get install -y libwebp-dev libjpeg62-turbo-dev && go vet ./pkg/... ./cmd/... && go test ./pkg/..."
  ```
  Os testes de queda (`pkg/whatsmeow/service/lifecycle_test.go` e `instance_routes_test.go`) usam o servidor falso de `pkg/whatsmeow/fakewa`: não precisam de número nem de internet. Com `-race` aparece uma corrida inofensiva dentro de `go.mau.fi/util/exsync`.
- **whatsmeow atrasada:** a cópia local é de 30/06/2026. Atualizar inteira é um trabalho à parte (o upstream mudou a fila, o status e o envio).
- **Voto de enquete:** corrigir a leitura do voto (upstream #219).
- **Capacidade:** cada número novo é mais uma conexão nesta mesma GO. Acompanhar CPU e memória.
- **Reinício:** a GO não avisa quando cai ou reinicia. A plataforma confere a conexão a cada 30 s (`check-whatsapp-connection`, modo `passive`).

## Registro de mudanças

| Data | Commit | Mudança |
|---|---|---|
| 27/10/2026 | `8b441ef` | Lista volta a aparecer; whatsmeow local; `VERSION` 0.7.2-komand1 |
| 27/10/2026 | `0b5da70` | Citação com o texto; `VERSION` 0.7.2-komand2 |
| 27/10/2026 | `40102eb` | Pedido de histórico vai para o próprio celular; `VERSION` 0.7.2-komand3 |
| 27/10/2026 | (compose `10e4f07`) | `CONNECT_ON_STARTUP=true` |
| 28/10/2026 | `fd3b9cf` | Rota `POST /user/lid-to-pn`; `VERSION` 0.7.2-komand4 (implantada e testada) |
| 28/10/2026 | `51f30be` | Botões de resposta como `InteractiveMessage` + `<biz>` completo; `VERSION` 0.7.2-komand5 (implantada e testada) |
| 29/10/2026 | (este PR) | Um container/pool compartilhado do whatsmeow (fim do vazamento de conexões); instância nunca pareada não reinicia sozinha; `VERSION` 0.7.2-komand6 (build e testes só no Easypanel) |
| 06/11/2026 | em preparação | Backport do ACK de `<status>` da whatsmeow; `VERSION` 0.7.2-komand7. Build e teste real pendentes. |
| 16/12/2026 | (este PR) | Reconexão refeita (itens 9 e 10); `VERSION` 0.7.2-komand8. Testes automáticos e imagem construída; teste com número real pendente. |
| 16/12/2026 | (este PR) | Aviso de limite de conversas novas e envio pelo LID (item 11); `VERSION` 0.7.2-komand9. Testes automáticos; teste com número real pendente. |
