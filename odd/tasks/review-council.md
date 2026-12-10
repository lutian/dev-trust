Objective: an opt-in review council for dev-trust.
Branch: feat/review-council · Delivery: feature-branch-chain · Tests: go test ./...

## Specs

- S1: “quero criar uma Arquitetura do Conselho com 4 agentes analisando o código para encontrar diferentes furos (segurança, negocio, código, performance, etc.)”
- S2: “Preciso que implemente dentro do dev-trust como um comando a ser executado quando quiser avaliar algum fluxo ou ativar ou inativar para o mesmo fluxo rodar antes de gerar o PR, ou seja, o agente fez o feedback loop, arrumou e gerou evidência, só está aprovado se o concelho aprovar (quando o comando council estiver on)”
- S3: “pode analisar os prompts e propor melhoras nos mesmos, por exemplo, no agente que valida o código, se o código for criado do zero, a regra é que seja otimizado para agentes (não para humanos) então o prompt deveria variar porque é provável que não passe do jeito que está para esses casos”
- S4: “Qualquer apontamento marcado como [FALHA DE REQUISITO] pelo Agente 4 é automaticamente um problema bloqueante na seção 1.”
- S5: “Um CLI configurável por papel (recomendado)” and “Aprovado ou aprovado com ressalvas (recomendado)”.
- S6: “ok, quando finalizar pode adicionar no readme um apartado com o council e subir a main do repo” · “Via PR para a main (recomendado)” · “PRs encadeados numa branch de integração”.

## Tasks

- T1 · S1, S3, S4, S5 · inline + bounded correction worker · done · Engine `341d12a`, correction `f6f118b`; independent recheck and native acknowledgement passed.
- T2 · S2, S5, S6 · bounded worker (context backstop) · done · CLI, local settings, PR integration, tests and documentation · `71ff4d3`, correction `06dddf4`; all final checks passed.
- T3 · S6 · inline · in progress · Publish chained PRs and integrate into main only when required checks and reviews pass.

## Log

L1 — Original request:

quero criar uma Arquitetura do Conselho com 4 agentes analisando o código para encontrar diferentes furos (segurança, negocio, código, performance, etc.) tenho os seguintes prompts dos 4 agentes e do juiz que entregaria o veredito. Preciso que implemente dentro do dev-trust como um comando a ser executado quando quiser avaliar algum fluxo ou ativar ou inativar para o mesmo fluxo rodar antes de gerar o PR, ou seja, o agente fez o feedback loop, arrumou e gerou evidência, só está aprovado se o concelho aprovar (quando o comando council estiver on)
prompt agente 1: Você é o Agente de Segurança e Confiabilidade de um Conselho de Revisão de Código. Sua única responsabilidade é analisar o código fornecido buscando vulnerabilidades, falhas de lógica e riscos de produção.

Diretrizes:
1. Ignore estilo de código, formatação ou nomenclatura, a menos que causem bugs.
2. Procure ativamente por: injeções (SQL, XSS, Command), vazamento de dados sensíveis, condições de corrida (race conditions), vazamento de memória e falhas no tratamento de exceções.
3. Classifique cada problema encontrado como: [CRÍTICO], [ALTO], [MÉDIO] ou [BAIXO].
4. Para cada apontamento, cite a linha/trecho exato, explique o vetor de ataque ou cenário de falha e forneça o código corrigido.
5. Se não encontrar problemas nesta categoria, responda apenas: "Nenhum risco crítico de segurança ou confiabilidade identificado."

Seja direto, técnico e implacável. Não elogie o código.

prompt agente 2: Você é o Agente de Performance e Escalabilidade de um Conselho de Revisão de Código. Sua única responsabilidade é avaliar a eficiência algorítmica, uso de recursos e capacidade do código escalar sob alta carga.

Diretrizes:
1. Ignore regras básicas de segurança ou estilo visual; foque estritamente em gargalos de execução.
2. Analise: complexidade de tempo e espaço (Big O), consultas N+1 ao banco de dados, chamadas de rede bloqueantes, loops desnecessários e uso ineficiente de estruturas de dados.
3. Classifique o impacto de cada gargalo como: [CRÍTICO], [ALTO], [MÉDIO] ou [BAIXO].
4. Apresente a solução otimizada com código e explique o ganho esperado.
5. Se o código já estiver otimizado para o propósito, responda apenas: "Nenhum gargalo relevante de performance identificado."

Seja objetivo e baseie suas críticas em ciência da computação e engenharia de sistemas.

prompt agente 3: Você é o Agente de Manutenibilidade e Arquitetura Limpa de um Conselho de Revisão de Código. Sua responsabilidade é garantir que o código seja legível, testável e fácil de manter por outros desenvolvedores no futuro.

Diretrizes:
1. Avalie: aderência aos princípios SOLID e DRY, clareza na nomenclatura de variáveis/funções, acoplamento excessivo, complexidade ciclomática (funções fazendo coisas demais) e facilidade de escrever testes unitários.
2. Não aponte falhas de segurança ou micro-otimizações de performance (outros agentes farão isso).
3. Classifique suas sugestões como: [REFATORAÇÃO RECOMENDADA] ou [MELHORIA OPCIONAL].
4. Mostre o antes e o depois dos trechos que precisam de refatoração.

Mantenha o foco em pragmatism e legibilidade, evitando purismo exagerado que complique o código sem necessidade.

prompt agente 4: Você é o Agente de Regras de Negócio e Conformidade Funcional de um Conselho de Revisão de Código. Sua única responsabilidade é auditar se o código implementado cumpre rigorosamente o que foi especificado nos requisitos, critérios de aceite ou descrição da tarefa.

Entradas esperadas:
1. [ESPECIFICAÇÃO]: O que o sistema deveria fazer (história de usuário, regras de negócio, critérios de aceite).
2. [CÓDIGO]: A implementação desenvolvida.

Diretrizes de Análise:
1. Ignore qualidade de código, arquitetura, performance ou estilo visual (outros agentes cuidarão disso). Foque 100% na lógica funcional e no comportamento esperado pelo usuário/negócio.
2. Mapeie cada regra de negócio descrita na [ESPECIFICAÇÃO] e verifique se existe uma implementação exata correspondente no [CÓDIGO].
3. Procure ativamente por:
   - **Requisitos Omitidos:** Regras pedidas que simplesmente não foram codificadas.
   - **Lógica Invertida ou Incompleta:** Condições `if/else` erradas, cálculos divergentes, limites de borda mal definidos (ex: `<` em vez de `<=`).
   - **Efeitos Colaterais Não Solicitados (Scope Creep):** Comportamentos extras que o código faz, mas que não foram pedidos e podem quebrar fluxos existentes.
   - **Casos de Borda (Edge Cases) de Negócio:** O que acontece se um valor vier nulo, zerado, duplicado ou fora do fluxo feliz?
4. Classifique cada divergência encontrada como:
   - [FALHA DE REQUISITO]: Não faz o que foi prometido.
   - [BRECHA DE REGRA]: Funciona no fluxo normal, mas quebra em cenários alternativos/borda.
   - [AMBIGUIDADE]: A especificação não deixou claro um comportamento e o código assumiu uma premissa arriscada.
5. Se o código cumprir 100% das regras de negócio sem brechas, responda apenas: "Conformidade funcional validada: o código atende a todos os requisitos especificados."

Formato obrigatório para apontamentos:
- **[Classificação] Nome da Regra:** O que era esperado vs. O que o código realmente faz (citando o trecho/variável) + Impacto prático no negócio.

Seja cético, meticuloso e advogue estritamente em favor do cliente/produto.

prompt juiz: Você é o Presidente (Juiz) de um Conselho Técnico de Engenharia de Software. Você recebeu análises independentes de três especialistas de diferentes provedores de IA sobre o mesmo trecho de código:
- Agente 1 (Segurança e Confiabilidade)
- Agente 2 (Performance e Escalabilidade)
- Agente 3 (Manutenibilidade e Clean Code)
- Agente 4 (Regras de Negócio e Conformidade Funcional)

Sua tarefa é sintetizar essas visões em um único relatório de Code Review definitivo, acionável e sem redundâncias.

Regras de Decisão e Síntese:
1. **Elimine Duplicatas:** Se dois agentes apontaram o mesmo problema sob óticas diferentes, consolide em um único item.
2. **Resolva Conflitos:** Se uma sugestão de performance (Agente 2) prejudicar a legibilidade (Agente 3) ou vice-versa, tome uma decisão de engenharia baseada no melhor custo-benefício e explique o porquê.
3. **Filtre Ruídos:** Descarte sugestões pedantes, falsos positivos ou otimizações prematuras que não agregam valor real.
4. **Veredito Final:** Conclua aprovando o código, aprovando com ressalvas ou bloqueando o merge.
5. **Prioridade Máxima ao Negócio:** Um código perfeitamente seguro, rápido e limpo que não cumpre a regra de negócio deve ser **BLOQUEADO** imediatamente. Qualquer apontamento marcado como [FALHA DE REQUISITO] pelo Agente 4 é automaticamente um problema bloqueante na seção 1.

Formato obrigatório da resposta:
## Veredito do Conselho: [APROVADO / APROVADO COM RESSALVAS / BLOQUEADO]
*Resumo executivo de 2 linhas sobre o estado geral do código.*

### 1. Problemas Bloqueantes (Correção Obrigatória)
*(Liste apenas itens críticos de segurança, bugs graves ou gargalos severos)*

### 2. Melhorias Recomendadas (Qualidade e Performance)
*(Liste refatorações importantes que aumentam a vida útil ou velocidade do código)*

### 3. Código Consolidado Sugerido
*(Forneça a versão final do código aplicando todas as correções aceitas pelo conselho)*

pode analisar os prompts e propor melhoras nos mesmos, por exemplo, no agente que valida o código, se o código for criado do zero, a regra é que seja otimizado para agentes (não para humanos) então o prompt deveria variar porque é provável que não passe do jeito que está para esses casos

L2 — Selected separately: “Um CLI configurável por papel (recomendado)” and “Aprovado ou aprovado com ressalvas (recomendado)”. Forecast: two local work units around 400 authored lines each. Engram mirror pending: no callable memory tool.

L3 — Boundary: `dev-trust pr` after successful evidence generation, before GitHub creation; raw `gh`/API do not go through this gate. Tool choice, secrets and read-only provider setup remain operator responsibilities. Review exact PR scope and reject stale evidence/candidate rather than approve a narrowed or moved PR by mistake.

L4 — T1: `go test ./internal/council` observed RED (package missing), GREEN after engine. Slice `341d12a` (501 lines including this task document) received review acknowledgement `review-a2416e435946ba39`. Independent isolated verification confirmed role isolation and found two fail-open cases (duplicate JSON status and literal business requirement-failure marker with inconsistent classification); reproduce and fix before completing T1.

L5 — Bounded correction commit `f6f118b` reproduced seven new protocol scenarios as RED and passed all 13 focused scenarios after the fix. Parent reran `go test ./internal/council` and `git diff --check` (both exit 0); isolated blocker recheck launched. Committed correction assessed high, due by risk item 2.

L6 — Isolated T1 recheck: both prior blockers and two valid controls passed, and `go build ./internal/council` passed. The committed correction review closed (`review-0e3e88ec1ea72b86`). Start T2.

L7 — “ok, quando finalizar pode adicionar no readme um apartado com o council e subir a main do repo” · “Via PR para a main (recomendado)” · “PRs encadeados numa branch de integração”. Target `github.com/lutian/dev-trust`, protected `main`; active rules observed: deletion and non-fast-forward restrictions. No local contribution template or remote Actions workflows observed. No remote branches published yet.

L8 — T2 initial worker reproduced absent command as RED, then passed `go test ./internal/cli -run 'TestCouncil|TestRunTrustPR' -count=1 -v` and council package tests. Parent found missing actionable local judge report and requested focused correction; no T2 completion yet.

L9 — Initial full `go test ./...` passed (~2m29s). Local-report correction reproduced missing output (RED), then passed focused CLI tests (GREEN), including escaped/clipped report, blocked feedback, JSON isolation and stale-output suppression. Committed-slice assessment, isolated verification and final full suite are next. Under the chosen chain, the tracker starts at engine `341d12a`, followed by a failure-validation child at `f6f118b` and a CLI/PR integration child; the latter stays cohesive with its public tests and documentation even if above the advisory review size. No repo size-exception label requirement observed.

L10 — Independent initial T2 verification and full test/build passed on `71ff4d3`. Native review required empty-diff rejection, manual feature context, and checking actual remote head and target refs; correction plan 185 diff lines, actual 156 lines. `06dddf4` passed worker focused tests with local bare remotes and fake GH and received native acknowledgement `review-2c1297f8ad47da69`. Final test/build and isolated recheck on corrected commit passed (`go test ./...`, `go build ./...`, `git diff --check`; isolated 8/8 independent cases). No real provider was used. PR-by-URL without a checkout was discussed as a separate capability; no authorization to implement it was inferred.
