# carto-reseau

Un serveur de tuiles vectorielles pour consulter un réseau de fibre optique (FTTH)
de plusieurs gigaoctets directement dans le navigateur.

> Projet réalisé dans un cadre professionnel, pour un opérateur d'infrastructure
> fibre départemental. Je le publie pour montrer la démarche, pas pour qu'on le
> déploie. Il n'y a aucune donnée réseau réelle dans le dépôt, et les captures
> ci-dessous sont floutées.

![Vue du réseau dans l'outil](docs/captures/vue-reseau-fibre.png)

## Le problème

Le réseau, c'est plusieurs Go de géométries (tracés de câbles, chambres, boîtes,
locaux...) stockées dans une base PostGIS, au format GraceTHD, le
modèle de données utilisé pour les réseaux fibre en France.

On le consulte tous les jours. Le souci, c'est que dès qu'on branche QGIS
directement sur la base et qu'on dézoome sur l'ensemble du réseau, ça rame.
Afficher des centaines de milliers d'objets et leurs tables attributaires à la volée, l'outil n'y arrive tout simplement pas.
Le point bloquant n'était pas la base, qui répond vite, mais l'affichage.

Autre chose qui faisait perdre du temps : pour lire le plan d'une boîte, il fallait
ouvrir des fichiers xlsx à côté, parfois plusieurs en même temps. L'info existait, mais
elle était éparpillée.

## L'idée

Générer les tuiles vectorielles à chaque mise à jour mensuelle de la base de données globale, puis les servir en HTTP.
Le navigateur ne demande que les tuiles de la zone affichée et les recharge au fur et
à mesure qu'on se déplace, donc ça reste fluide même sur tout le réseau. J'ai complété
ça par des seuils de zoom : les points et les étiquettes n'apparaissent qu'une fois
suffisamment zoomé, pour ne pas afficher des dizaines de milliers d'objets à la fois.

```mermaid
flowchart LR
    A[("PostGIS<br/>schéma GraceTHD")] -->|exporter Go| B["GeoJSON"]
    B -->|Tippecanoe| C[".mbtiles<br/>par couche"]
    C -->|tile-join| D[("master.mbtiles")]
    D --> E["Serveur Go<br/>+ cache mémoire"]
    E -->|tuiles vectorielles HTTP| F["Navigateur<br/>MapLibre GL JS"]
```

En pratique, il y a deux programmes en Go :

- **L'exporter** (dossier `exporter/`) se connecte à PostGIS, sort chaque couche
  en GeoJSON, la passe à Tippecanoe pour fabriquer les tuiles, puis fusionne le
  tout en un seul fichier `.mbtiles`. Il génère aussi l'index de recherche.
- **Le serveur** (`main.go` à la racine) lit les tuiles depuis ces fichiers
  `.mbtiles` (du SQLite), avec un petit cache mémoire pour les tuiles les plus
  demandées, et sert l'interface web.

### Les plans de boîte, directement dans l'outil

C'est le choix dont je suis le plus satisfait. Chaque boîte de la carte est cliquable,
et son plan d'épissurage s'affiche directement dans l'interface. On y retrouve toutes les informations de la boîte en plus de son plan, et un bouton Google Maps ouvre l'emplacement réel de l'objet.

Les plans sont stockés à l'avance dans une base SQLite dédiée (`pdb.db`, un plan HTML
par boîte) et le serveur les renvoie à la demande. L'idée de départ était simple,
plutôt que de faire jongler les équipes entre la carte et quinze fichiers ouverts en
parallèle, tout est au même endroit, accessible d'un clic dans un outil unique.

![Plan de boîte affiché dans l'outil](docs/captures/plan-boite.png)

> Sur les deux captures, les fonds de carte et les identifiants réseau sont floutés
> volontairement : rien de réel n'y est lisible.

## Les choix techniques

**Go**, parce que ça compile en un seul exécutable, sans rien à installer sur les
postes. On copie le fichier, ça tourne. C'est pratique pour distribuer l'outil aux
équipes sous Windows. La concurrence intégrée au langage sert aussi pour lancer les
exports en parallèle.

**Les tuiles vectorielles** (Tippecanoe + MapLibre), parce que le vrai goulot était le
rendu, pas la donnée. En pré-calculant les tuiles, c'est le GPU du navigateur qui fait
le travail, et la navigation redevient fluide.

**SQLite / MBTiles** : un seul fichier par jeu de tuiles, lecture rapide, rien à
administrer. Le driver SQLite est en Go pur (`modernc.org/sqlite`), donc pas de
dépendance C à gérer, et la compilation reste simple.

Pourquoi pas QGIS Server ou GeoServer ? Trop lourd à déployer et à maintenir pour un
besoin de consultation en lecture seule. Je voulais un binaire léger qu'on lance en
double-clic, pas une infrastructure.

## Ce que je referais autrement

Il y a deux fichiers `config.json` presque identiques, un pour le serveur et un pour
l'exporter. À fusionner, et à basculer plutôt sur des variables d'environnement.

Le frontend est un seul `index.html` d'environ 120 Ko, avec le HTML, le CSS et le JS
mélangés. C'est pratique à distribuer, mais pas tenable à maintenir : ça mériterait
d'être découpé.

Les requêtes SQL sont construites avec `fmt.Sprintf` en y injectant le nom du schéma.
Ici c'est sans risque (le schéma vient de la config, jamais d'une saisie utilisateur),
mais je passerais par quelque chose de plus propre.

Et il reste quelques `os.Create` dont je ne regarde pas l'erreur retournée.

## Ce qui manque (et je l'assume)

- Pas de tests automatisés.
- Pas d'authentification, c'est pensé pour tourner sur un réseau interne de confiance.
- Le CORS est ouvert en grand.
- Le cache de tuiles est basique, un LRU en mémoire à taille fixe, et on régénère
  tout à chaque export.
- Pas de rechargement à chaud, pour mettre à jour les tuiles, on relance le serveur.
- Le dépôt ne tourne pas tout seul, il faut une base PostGIS déjà remplie. La structure
  attendue est décrite dans [`schema.example.sql`](schema.example.sql).

## La stack

Go, PostgreSQL / PostGIS, Tippecanoe, MapLibre GL JS, MBTiles (SQLite).

## Faire tourner le projet

Il faut une base PostGIS au format GraceTHD (non fournie).

```bash
# 1. Configurer l'accès à la base
cp config.example.json config.json
cp exporter/config.example.json exporter/config.json
# puis éditer les deux avec les vrais identifiants (ces fichiers sont gitignorés)

# 2. Générer les tuiles (Tippecanoe doit être installé)
cd exporter && go run . && cd ..

# 3. Lancer le serveur
go run .
# → http://localhost:8080
```

La structure de la base est décrite dans [`schema.example.sql`](schema.example.sql),
avec les tables GraceTHD et quelques lignes inventées pour comprendre la forme.

## Licence

[MIT](LICENSE).
