-- ─────────────────────────────────────────────────────────────────────────────
-- schema.example.sql
--
-- Schéma MINIMAL et FICTIF illustrant la structure attendue par l'exporter.
-- Objectif : comprendre le modèle de données sans avoir accès à la vraie base.
--
-- Les noms de tables/colonnes suivent la norme sectorielle GraceTHD
-- (modèle de données national pour les réseaux FTTH en France).
-- Le nom de schéma « reseau » est générique — adaptez-le à votre installation
-- via db_schema dans config.json.
--
-- Géométries en Lambert-93 (EPSG:2154). L'exporter les reprojette en 4326.
-- Les données ci-dessous sont 100 % INVENTÉES.
-- ─────────────────────────────────────────────────────────────────────────────

CREATE EXTENSION IF NOT EXISTS postgis;
CREATE SCHEMA IF NOT EXISTS reseau;

-- ── Nœuds : support géométrique commun (points techniques, sites…) ────────────
CREATE TABLE reseau.t_noeud (
    nd_code text PRIMARY KEY,
    geom    geometry(Point, 2154)
);

-- ── Cheminements : tracés de génie civil (fourreaux, aériens…) ────────────────
CREATE TABLE reseau.t_cheminement (
    cm_code    text PRIMARY KEY,
    cm_perirec text,           -- périmètre de raccordement
    cm_ndcode1 text,           -- nœud extrémité 1
    cm_ndcode2 text,           -- nœud extrémité 2
    cm_compo   text,           -- composition
    cm_statut  text,           -- ex : EXPLOITATION, ETUDE
    cm_avct    text,           -- avancement
    cm_typelog text,           -- type logique
    cm_typ_imp text,           -- type d'implantation (souterrain, aérien…)
    cm_prop    text,           -- propriétaire
    cm_gest    text,           -- gestionnaire
    cm_codeext text,           -- code externe
    cm_comment text,
    geom       geometry(LineString, 2154)
);

-- ── Points techniques : chambres, poteaux, armoires… ──────────────────────────
CREATE TABLE reseau.t_ptech (
    pt_code    text PRIMARY KEY,
    pt_etiquet text,           -- étiquette affichée
    pt_typephy text,           -- type physique
    pt_nd_code text REFERENCES reseau.t_noeud(nd_code)
);

-- ── Boîtes (EBP : Élément de Branchement Passif) ──────────────────────────────
CREATE TABLE reseau.t_ebp (
    bp_code    text PRIMARY KEY,
    bp_etiquet text,
    bp_statut  text,
    bp_pt_code text REFERENCES reseau.t_ptech(pt_code)
);

-- ── Câbles (attributs) ────────────────────────────────────────────────────────
CREATE TABLE reseau.t_cable (
    cb_code    text PRIMARY KEY,
    cb_etiquet text,
    cb_capafo  text,           -- capacité en fibres optiques
    cb_avct    text
);

-- ── Tracés des câbles (géométrie) ─────────────────────────────────────────────
CREATE TABLE reseau.t_cableline (
    cl_cb_code text REFERENCES reseau.t_cable(cb_code),
    geom       geometry(LineString, 2154)
);

-- ── Sites (logements/locaux raccordables ET sites réseau) ─────────────────────
CREATE TABLE reseau.t_site (
    st_code    text PRIMARY KEY,
    st_nd_code text REFERENCES reseau.t_noeud(nd_code),
    st_typelog text            -- 'CLIENT' (SUF/locaux) ou 'RESEAU' (site technique)
);

-- ── Locaux techniques (rattachés à un site réseau) ────────────────────────────
CREATE TABLE reseau.t_local (
    lc_st_code text REFERENCES reseau.t_site(st_code),
    lc_codeext text
);

-- ─────────────────────────────────────────────────────────────────────────────
-- Données fictives (quelques lignes pour comprendre la forme)
-- ─────────────────────────────────────────────────────────────────────────────

INSERT INTO reseau.t_noeud (nd_code, geom) VALUES
    ('ND-0001', ST_SetSRID(ST_MakePoint(850000, 6500000), 2154)),
    ('ND-0002', ST_SetSRID(ST_MakePoint(850120, 6500080), 2154)),
    ('ND-0003', ST_SetSRID(ST_MakePoint(850260, 6500150), 2154));

INSERT INTO reseau.t_cheminement
    (cm_code, cm_statut, cm_avct, cm_typ_imp, cm_prop, cm_gest, geom) VALUES
    ('CM-0001', 'EXPLOITATION', 'TERMINE', 'SOUTERRAIN', 'OP-FICTIF', 'OP-FICTIF',
     ST_SetSRID(ST_MakeLine(ST_MakePoint(850000, 6500000), ST_MakePoint(850120, 6500080)), 2154)),
    ('CM-0002', 'ETUDE', 'EN_COURS', 'AERIEN', 'OP-FICTIF', 'OP-FICTIF',
     ST_SetSRID(ST_MakeLine(ST_MakePoint(850120, 6500080), ST_MakePoint(850260, 6500150)), 2154));

INSERT INTO reseau.t_ptech (pt_code, pt_etiquet, pt_typephy, pt_nd_code) VALUES
    ('PT-0001', 'CHAMBRE L2T', 'CHAMBRE', 'ND-0001'),
    ('PT-0002', 'POTEAU',      'APPUI',   'ND-0002');

INSERT INTO reseau.t_ebp (bp_code, bp_etiquet, bp_statut, bp_pt_code) VALUES
    ('BP-0001', 'PBO-01', 'EXPLOITATION', 'PT-0001'),
    ('BP-0002', 'PBO-02', 'ETUDE',        'PT-0002');

INSERT INTO reseau.t_cable (cb_code, cb_etiquet, cb_capafo, cb_avct) VALUES
    ('CB-0001', 'CABLE-72FO', '72', 'TERMINE'),
    ('CB-0002', 'CABLE-12FO', '12', 'EN_COURS');

INSERT INTO reseau.t_cableline (cl_cb_code, geom) VALUES
    ('CB-0001', ST_SetSRID(ST_MakeLine(ST_MakePoint(850000, 6500000), ST_MakePoint(850120, 6500080)), 2154)),
    ('CB-0002', ST_SetSRID(ST_MakeLine(ST_MakePoint(850120, 6500080), ST_MakePoint(850260, 6500150)), 2154));

INSERT INTO reseau.t_site (st_code, st_nd_code, st_typelog) VALUES
    ('ST-0001', 'ND-0001', 'RESEAU'),
    ('ST-0002', 'ND-0003', 'CLIENT');

INSERT INTO reseau.t_local (lc_st_code, lc_codeext) VALUES
    ('ST-0001', 'NRO-FICTIF-01');
