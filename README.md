# carto-reseau

Serveur de **tuiles vectorielles** pour consulter un réseau de fibre optique (FTTH)
de plusieurs gigaoctets directement dans le navigateur, en temps réel.

> Projet personnel réalisé dans le cadre professionnel, pour un opérateur
> d'infrastructure fibre départemental. Le code est publié à des fins de démonstration ;
> aucune donnée réseau réelle n'est incluse dans ce dépôt.

---

## Le problème

Le réseau représente **plusieurs Go** de données géographiques (tracés de câbles,
chambres, boîtes, points de branchement…) stockées dans une base **PostGIS** au
format **GraceTHD** (le modèle de données national des réseaux FTTH en France).

La consultation est quotidienne, mais les outils SIG classiques (QGIS branché
directement sur la base) **saturent** dès qu'on dézoome sur l'ensemble du réseau :
le rendu de centaines de milliers de géométries à la volée rend l'outil inutilisable.
Le goulot d'étranglement n'était pas la base — c'était le **rendu**.

Second problème, plus insidieux : pour comprendre une boîte, les équipes devaient
**jongler entre la carte et des dizaines de fichiers de plans** ouverts à côté.
L'information existait, mais elle était éparpillée.

## La solution

Pré-générer des **tuiles vectorielles** une fois, puis les servir en HTTP.
Le rendu se fait côté navigateur, uniquement sur ce qui est visible à l'écran.

```mermaid
flowchart LR
    A[(PostGIS<br/>schéma GraceTHD)] -->|exporter Go| B[GeoJSON]
    B -->|Tippecanoe| C[.mbtiles<br/>par couche]
    C -->|tile-join| D[(master.mbtiles)]
    D --> E[Serveur Go<br/>+ cache LRU]
    E -->|tuiles vectorielles<br/>HTTP| F[Navigateur<br/>MapLibre GL JS]
```

Deux exécutables Go :

- **`exporter/`** — se connecte à PostGIS, exporte chaque couche en GeoJSON,
  appelle **Tippecanoe** pour générer les tuiles, puis fusionne le tout
  (`tile-join`) en un fichier maître `.mbtiles`. Génère aussi un index de
  recherche global (`search_index.json`).
- **racine (`main.go`)** — sert les tuiles depuis les fichiers `.mbtiles`
  (SQLite), avec un **cache LRU** en mémoire pour les tuiles chaudes, et sert
  l'interface web statique (MapLibre GL JS).

### Tout sous la main : les plans de boîte intégrés

La fonctionnalité qui change tout au quotidien : **chaque boîte de la carte est
cliquable et affiche directement son plan** (plan d'épissurage) dans l'interface,
sans quitter l'outil ni ouvrir le moindre fichier externe.

Les plans sont pré-stockés dans une base SQLite dédiée (`pdb.db`, une entrée HTML
par code de boîte) et servis à la volée par le serveur. C'est un **choix assumé** :
plutôt que de laisser les équipes ouvrir des dizaines de fichiers en parallèle, on
regroupe la carte **et** les plans dans une seule application. Un seul écran, tout
est accessible d'un clic.

## Captures

**Vue du réseau** — cheminements, points techniques et câbles superposés, avec un
câble sélectionné mis en surbrillance.

![Vue du réseau fibre dans carto-reseau](docs/captures/vue-reseau-fibre.png)

**Plan de boîte intégré** — le plan d'épissurage d'une boîte s'ouvre directement
dans l'interface, sans ouvrir le moindre fichier externe.

![Plan de boîte intégré dans l'outil](docs/captures/plan-boite.png)

> _Fonds de carte et identifiants réseau volontairement floutés :
> aucune donnée réelle n'est lisible sur ces captures._

## Choix techniques

- **Go** — un exécutable autonome, sans runtime à installer, distribuable en
  copier-coller aux équipes sous Windows. Concurrence native (les exports de
  couches tournent en parallèle).
- **Tuiles vectorielles (Tippecanoe + MapLibre)** — le vrai goulot était le
  rendu de masse, pas la base. Pré-calculer les tuiles déporte le rendu sur le
  GPU du navigateur et rend la navigation fluide même sur tout le réseau.
- **MBTiles / SQLite** — un seul fichier par jeu de tuiles, lecture rapide,
  aucune dépendance serveur. Le driver SQLite est en Go pur (`modernc.org/sqlite`),
  donc **aucune dépendance C** : la compilation reste triviale.
- **Pourquoi pas QGIS Server / GeoServer ?** — trop lourds à déployer et à
  maintenir pour le besoin (consultation en lecture seule). L'objectif était un
  binaire léger qu'on lance en double-clic, pas une infrastructure serveur.

## Ce que je referais autrement

- **Configuration** : deux fichiers `config.json` dupliqués (serveur + exporter)
  pour la même base — à unifier, et à basculer sur des variables d'environnement.
- **Le frontend est un unique `index.html`** de ~120 Ko (HTML + CSS + JS mêlés).
  Pratique pour distribuer, mais difficile à maintenir : mériterait d'être découpé.
- **Requêtes SQL construites par `fmt.Sprintf`** avec le nom de schéma : acceptable
  ici (schéma fixé par config, pas d'entrée utilisateur), mais je passerais par une
  vraie couche d'accès aux données.
- **Gestion d'erreurs** : plusieurs `os.Create` dont l'erreur est ignorée.

## Limites connues

- **Pas de tests automatisés.**
- **Pas d'authentification** — pensé pour un usage en réseau interne de confiance.
- **CORS grand ouvert** (`Access-Control-Allow-Origin: *`).
- **Cache de tuiles naïf** : LRU en mémoire à taille fixe (2048 entrées), pas de
  persistance ni d'invalidation fine — on re-génère tout à chaque export.
- **Pas de rechargement à chaud** : régénérer les tuiles impose de relancer.
- Le dépôt **n'est pas déployable en l'état** : il faut une base PostGIS remplie
  de données GraceTHD. Voir [`schema.example.sql`](schema.example.sql) pour la structure.

## Stack

**Go** · **PostgreSQL / PostGIS** · **Tippecanoe** · **MapLibre GL JS** · **MBTiles (SQLite)**

## Utilisation

> Nécessite une base PostGIS au format GraceTHD (non fournie).

```bash
# 1. Configurer l'accès à la base
cp config.example.json config.json
cp exporter/config.example.json exporter/config.json
# → éditer les deux avec les identifiants réels (ces fichiers sont gitignorés)

# 2. Générer les tuiles (nécessite Tippecanoe installé)
cd exporter && go run . && cd ..

# 3. Lancer le serveur
go run .
# → http://localhost:8080
```

La structure de la base attendue est documentée dans
[`schema.example.sql`](schema.example.sql) (tables GraceTHD + données fictives).

## Licence

[MIT](LICENSE)
