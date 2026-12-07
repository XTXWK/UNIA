"""Camada única de chamadas ao modelo de linguagem (B3).

Os jobs só conhecem a interface `ClienteLLM`; a implementação (OpenRouter pelo SDK da OpenAI)
e o modelo vêm da configuração. Nos testes, `ClienteFalso`, sem rede.
"""
