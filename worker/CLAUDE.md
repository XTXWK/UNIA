# Worker (Python)
- Python com type hints, `ruff` e `pytest`. Gerenciador de dependências: proponha no plano.
- O worker só lê jobs da tabela, processa e grava o resultado. Não decide permissão nem nota final.
- Contrato dos jobs em `docs/spec/jobs.md`. Validar entrada e saída contra esquema (pydantic ou similar).
- Chamadas de IA sempre por uma interface (cliente de LLM), nunca direto no código dos jobs. Validar a resposta contra o esquema antes de gravar.
- Chave do OpenRouter por variável de ambiente, validada na inicialização (o SDK pode cair na chave da OpenAI se vier vazia).
- Texto do aluno vai ao modelo como dado delimitado, nunca misturado às instruções.
