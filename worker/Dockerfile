# Worker (B2). Python 3.12, a mesma versão do ambiente local (veja worker/README.md).
FROM python:3.12-slim

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PYTHONPATH=/app/src \
    WORKER_ARQUIVO_BATIMENTO=/tmp/worker-batimento

WORKDIR /app
COPY requirements.txt .
# Tudo com hash e sem resolver dependências por conta própria; pip check confere que nada falta.
RUN pip install --no-cache-dir --require-hashes --no-deps -r requirements.txt && pip check

COPY src ./src

RUN useradd --create-home --uid 10001 worker
USER worker

HEALTHCHECK --interval=5s --timeout=5s --start-period=10s --retries=12 \
    CMD ["python", "-m", "worker.saude"]

CMD ["python", "-m", "worker"]
