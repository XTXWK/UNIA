"""Critérios de pronto da B2 sobre a fila (tabela jobs)."""

from __future__ import annotations

import threading
from collections import Counter
from datetime import timedelta

import psycopg
from psycopg.types.json import Jsonb

from worker import fila
from worker.config import Config
from worker.laco import Worker
from worker.registro import Contexto, ErroPermanente, ErroRetentavel


def inserir(
    conn: psycopg.Connection, tipo: str = "teste_eco", payload=None, max_tentativas=3
) -> int:
    row = conn.execute(
        "INSERT INTO jobs (tipo, payload, max_tentativas) VALUES (%s, %s, %s) RETURNING id",
        (tipo, Jsonb(payload or {"mensagem": "oi"}), max_tentativas),
    ).fetchone()
    conn.commit()
    assert row is not None
    return row[0]


def ler(conn: psycopg.Connection, job_id: int) -> dict:
    cur = conn.execute(
        "SELECT status, result, erro, tentativas, locked_until, run_after FROM jobs WHERE id = %s",
        (job_id,),
    )
    nomes = [d.name for d in cur.description]
    row = cur.fetchone()
    conn.commit()
    assert row is not None
    return dict(zip(nomes, row, strict=True))


def vencer_posse(conn: psycopg.Connection, job_id: int) -> None:
    conn.execute(
        "UPDATE jobs SET locked_until = now() - interval '1 second' WHERE id = %s", (job_id,)
    )
    conn.commit()


def config(**kw) -> Config:
    base = {
        "database_url": "postgres://nao-usado",
        "tipos": frozenset({"teste_eco"}),
        "posse": timedelta(seconds=60),
        "espera_base": timedelta(seconds=10),
        "espera_max": timedelta(seconds=600),
    }
    base.update(kw)
    return Config(**base)


# --- pega job com SKIP LOCKED, marca running e define locked_until ---------------------------


def test_pegar_marca_running_conta_tentativa_e_define_posse(conn):
    job_id = inserir(conn)
    posse = fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    assert posse is not None and posse.id == job_id
    linha = ler(conn, job_id)
    assert linha["status"] == "running"
    assert linha["tentativas"] == 1
    assert linha["locked_until"] == posse.token
    agora = conn.execute("SELECT now()").fetchone()[0]
    conn.commit()
    assert timedelta(seconds=50) < linha["locked_until"] - agora <= timedelta(seconds=61)


def test_pegar_pula_linha_travada_por_outra_transacao(conn, db_url):
    primeiro = inserir(conn)
    segundo = inserir(conn)
    with psycopg.connect(db_url) as outra:
        # Outra transação segura o primeiro job (como um worker no meio da posse).
        outra.execute("SELECT id FROM jobs WHERE id = %s FOR UPDATE", (primeiro,))
        posse = fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
        assert posse is not None and posse.id == segundo
        outra.rollback()


def test_pegar_respeita_tipo_e_run_after(conn):
    inserir(conn, tipo="outro_tipo")
    futuro = inserir(conn)
    conn.execute("UPDATE jobs SET run_after = now() + interval '1 hour' WHERE id = %s", (futuro,))
    conn.commit()
    assert fila.pegar(conn, ["teste_eco"], timedelta(seconds=60)) is None
    assert fila.pegar(conn, [], timedelta(seconds=60)) is None


def test_workers_concorrentes_processam_cada_job_uma_vez(db_url, conn):
    ids = [inserir(conn, payload={"mensagem": f"m{i}"}) for i in range(30)]
    chamadas: Counter[int] = Counter()
    trava = threading.Lock()

    def eco(payload: dict, ctx: Contexto) -> dict:
        with trava:
            chamadas[ctx.job_id] += 1
        return {"eco": payload["mensagem"]}

    def rodar() -> None:
        with psycopg.connect(db_url) as c:
            w = Worker(c, {"teste_eco": eco}, config())
            while w.executar_um():
                pass

    threads = [threading.Thread(target=rodar) for _ in range(5)]
    for t in threads:
        t.start()
    for t in threads:
        t.join(timeout=60)
    assert sorted(chamadas) == sorted(ids)
    assert set(chamadas.values()) == {1}
    for job_id in ids:
        assert ler(conn, job_id)["status"] == "done"


# --- processar o mesmo job duas vezes não duplica resultado ---------------------------------


def test_concluir_duas_vezes_nao_muda_resultado(conn):
    job_id = inserir(conn)
    posse = fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    assert fila.concluir(conn, posse, {"v": 1}) is True
    assert fila.concluir(conn, posse, {"v": 2}) is False
    assert ler(conn, job_id)["result"] == {"v": 1}


def test_job_concluido_nao_e_pego_de_novo(conn):
    job_id = inserir(conn)
    w = Worker(conn, {"teste_eco": lambda p, c: {"ok": True}}, config())
    assert w.executar_um() is True
    assert w.executar_um() is False
    linha = ler(conn, job_id)
    assert linha["status"] == "done" and linha["tentativas"] == 1


def test_worker_atrasado_com_posse_velha_nao_sobrescreve(conn):
    job_id = inserir(conn)
    atrasado = fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    vencer_posse(conn, job_id)
    assert fila.recuperar_vencidos(conn) == 1
    novo = fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    assert novo is not None and novo.token != atrasado.token
    assert fila.concluir(conn, novo, {"de": "novo"}) is True
    assert fila.concluir(conn, atrasado, {"de": "atrasado"}) is False
    assert fila.falhar(conn, atrasado, "x", permanente=True, espera=timedelta(0)) is False
    linha = ler(conn, job_id)
    assert linha["status"] == "done" and linha["result"] == {"de": "novo"}
    assert linha["tentativas"] == 2


def test_atrasado_ainda_dono_pode_concluir(conn):
    """Posse vencida mas ninguém retomou: o dono ainda grava (nada se perde)."""
    job_id = inserir(conn)
    posse = fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    vencer_posse(conn, job_id)
    posse_vencida = fila.Posse(**{**posse.__dict__, "token": ler(conn, job_id)["locked_until"]})
    assert fila.concluir(conn, posse_vencida, {"ok": 1}) is True


# --- tentativas e max_tentativas; esgotou, vira failed com o erro ----------------------------


def test_erro_retentavel_volta_para_fila_com_espera_e_erro(conn):
    job_id = inserir(conn, max_tentativas=3)

    def falha(p, c):
        raise ErroRetentavel("provedor indisponível")

    w = Worker(conn, {"teste_eco": falha}, config())
    assert w.executar_um() is True
    linha = ler(conn, job_id)
    assert linha["status"] == "pending"
    assert linha["erro"] == "provedor indisponível"
    assert linha["locked_until"] is None
    agora = conn.execute("SELECT now()").fetchone()[0]
    conn.commit()
    assert linha["run_after"] > agora + timedelta(seconds=5)


def test_espera_cresce_e_tem_teto():
    cfg = config(espera_base=timedelta(seconds=10), espera_max=timedelta(seconds=25))
    assert Worker.espera(cfg, 1) == timedelta(seconds=10)
    assert Worker.espera(cfg, 2) == timedelta(seconds=20)
    assert Worker.espera(cfg, 3) == timedelta(seconds=25)
    assert Worker.espera(cfg, 60) == timedelta(seconds=25)


def test_esgotou_tentativas_vira_failed_com_erro(conn):
    job_id = inserir(conn, max_tentativas=2)

    def falha(p, c):
        raise ErroRetentavel(f"falhou na tentativa {c.tentativa}")

    w = Worker(conn, {"teste_eco": falha}, config(espera_base=timedelta(0)))
    assert w.executar_um() is True
    assert ler(conn, job_id)["status"] == "pending"
    assert w.executar_um() is True
    linha = ler(conn, job_id)
    assert linha["status"] == "failed"
    assert linha["erro"] == "falhou na tentativa 2"
    assert linha["tentativas"] == 2
    assert w.executar_um() is False


def test_erro_permanente_falha_na_hora(conn):
    job_id = inserir(conn, max_tentativas=5)

    def falha(p, c):
        raise ErroPermanente("payload inválido: mensagem")

    w = Worker(conn, {"teste_eco": falha}, config())
    w.executar_um()
    linha = ler(conn, job_id)
    assert linha["status"] == "failed" and linha["tentativas"] == 1
    assert linha["erro"] == "payload inválido: mensagem"


def test_excecao_inesperada_nao_vaza_mensagem(conn):
    """A mensagem pode conter dados do payload (texto de aluno): só o tipo vai ao erro."""
    job_id = inserir(conn)

    def falha(p, c):
        raise ValueError("texto secreto do aluno")

    w = Worker(conn, {"teste_eco": falha}, config())
    w.executar_um()
    linha = ler(conn, job_id)
    assert linha["status"] == "pending"
    assert "secreto" not in linha["erro"]
    assert "ValueError" in linha["erro"]


def test_resultado_nao_serializavel_vira_erro_sem_gravar(conn):
    job_id = inserir(conn, max_tentativas=1)
    w = Worker(conn, {"teste_eco": lambda p, c: {"x": object()}}, config())
    w.executar_um()
    linha = ler(conn, job_id)
    assert linha["status"] == "failed" and linha["result"] is None


def test_erro_longo_e_truncado(conn):
    job_id = inserir(conn, max_tentativas=1)

    def falha(p, c):
        raise ErroPermanente("x" * 10_000)

    Worker(conn, {"teste_eco": falha}, config()).executar_um()
    assert len(ler(conn, job_id)["erro"]) <= 1000


def test_posse_vencida_volta_para_fila_ou_falha_quando_esgotada(conn):
    volta = inserir(conn, max_tentativas=3)
    esgota = inserir(conn, max_tentativas=1)
    fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    vencer_posse(conn, volta)
    vencer_posse(conn, esgota)
    assert fila.recuperar_vencidos(conn) == 2
    a, b = ler(conn, volta), ler(conn, esgota)
    assert a["status"] == "pending" and a["tentativas"] == 1 and a["locked_until"] is None
    assert b["status"] == "failed" and "posse vencida" in b["erro"]


def test_posse_em_dia_nao_e_recuperada(conn):
    job_id = inserir(conn)
    fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    assert fila.recuperar_vencidos(conn) == 0
    assert ler(conn, job_id)["status"] == "running"


def test_pendente_sem_tentativas_restantes_vira_failed(conn):
    """Linha pendente com tentativas esgotadas (gravada fora do worker) não fica presa."""
    job_id = inserir(conn, max_tentativas=1)
    conn.execute("UPDATE jobs SET tentativas = 1 WHERE id = %s", (job_id,))
    conn.commit()
    assert fila.pegar(conn, ["teste_eco"], timedelta(seconds=60)) is None
    fila.recuperar_vencidos(conn)
    assert ler(conn, job_id)["status"] == "failed"


def test_tipo_sem_handler_falha_permanente(conn):
    job_id = inserir(conn)
    w = Worker(conn, {}, config())
    # O worker só pega tipos que conhece; forçado, falha permanente.
    posse = fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    w.processar(posse)
    assert ler(conn, job_id)["status"] == "failed"


def test_resultado_com_caractere_nulo_falha_na_mesma_posse(conn):
    job_id = inserir(conn, max_tentativas=3)
    w = Worker(conn, {"teste_eco": lambda p, c: {"x": "a" + chr(0) + "b"}}, config())
    w.executar_um()
    linha = ler(conn, job_id)
    assert linha["status"] == "failed" and linha["tentativas"] == 1
    assert linha["erro"] == "resultado do job contém caractere nulo"


def test_erro_com_caractere_nulo_e_gravado_sem_ele(conn):
    job_id = inserir(conn, max_tentativas=1)

    def falha(p, c):
        raise ErroPermanente("a" + chr(0) + "b")

    Worker(conn, {"teste_eco": falha}, config()).executar_um()
    assert ler(conn, job_id)["erro"] == "ab"


def test_falhar_com_posse_velha_nao_altera_nada(conn):
    job_id = inserir(conn)
    atrasado = fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    vencer_posse(conn, job_id)
    fila.recuperar_vencidos(conn)
    novo = fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    antes = ler(conn, job_id)
    assert fila.falhar(conn, atrasado, "velho", permanente=True, espera=timedelta(0)) is False
    assert ler(conn, job_id) == antes
    assert antes["locked_until"] == novo.token


def test_recuperar_concorrente_com_concluir_do_dono_grava_uma_vez(conn, db_url):
    """O dono conclui enquanto a varredura disputa a linha: um resultado só, sem retomada."""
    job_id = inserir(conn)
    posse = fila.pegar(conn, ["teste_eco"], timedelta(seconds=60))
    vencer_posse(conn, job_id)
    posse = fila.Posse(**{**posse.__dict__, "token": ler(conn, job_id)["locked_until"]})
    with psycopg.connect(db_url) as dono:
        with dono.transaction():
            dono.execute("SELECT 1 FROM jobs WHERE id = %s FOR UPDATE", (job_id,))
            # Com a linha travada pelo dono, a varredura pula o job (SKIP LOCKED).
            assert fila.recuperar_vencidos(conn) == 0
        assert fila.concluir(dono, posse, {"ok": 1}) is True
    assert fila.recuperar_vencidos(conn) == 0
    linha = ler(conn, job_id)
    assert linha["status"] == "done" and linha["result"] == {"ok": 1}


def test_pendente_esgotado_mantem_o_erro_anterior(conn):
    job_id = inserir(conn, max_tentativas=1)
    conn.execute("UPDATE jobs SET tentativas = 1, erro = 'provedor fora' WHERE id = %s", (job_id,))
    conn.commit()
    fila.recuperar_vencidos(conn)
    assert ler(conn, job_id)["erro"] == "provedor fora; tentativas esgotadas"
