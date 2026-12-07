-- Limite de pedidos de rascunho por professor por hora: a contagem filtra os
-- rascunhos com job de IA do professor na última hora (provas.checarLimite).
CREATE INDEX provas_rascunhos_professor_idx ON provas (criado_por, criado_em)
    WHERE rascunho_job_id IS NOT NULL;
