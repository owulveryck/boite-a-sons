# Boîte à sons

PWA statique, hébergée sur GitHub Pages : un bouton par son. On ajoute les sons depuis la
page (bouton + ou glisser-déposer), un fichier audio à la fois ou un zip qui en
contient plusieurs. Les sons sont stockés sur l'appareil (IndexedDB) et fonctionnent hors
ligne. Rien n'est envoyé sur un serveur : chaque appareil a sa propre boîte.

Un son qui porte le même nom qu'un son existant le remplace. Un appui long sur un son, ou
« Modifier » (crayon), fait trembler les icônes : la croix supprime un son ; en touchant
un son, on peut changer sa couleur ou son nom dans le bandeau du bas. « Terminé », ou toucher à
côté des icônes, revient à la normale.

« À fond », en bas de l'écran, amplifie les sons tant qu'il est actif. Le volume de l'appareil
ne change pas : une page web n'y a pas accès.

« Partager » (flèche) : touchez les sons voulus (ou « Tout »), puis « Envoyer ». Un zip est créé sur
l'appareil et proposé au menu de partage du système ; si le navigateur ne sait pas partager
un zip, il est téléchargé. Le destinataire l'ajoute tel quel à sa boîte avec le bouton +.

Le bouton + propose aussi d'importer depuis une adresse : celle du serveur de répliques
(voir plus bas), qui affiche ses sons à cocher, ou celle d'un mp3 ou d'un zip.

Formats : mp3, m4a, aac, wav, ogg, oga, opus, flac, webm. Dans un zip, les dossiers sont
parcourus et les autres fichiers ignorés.

## Mise en place

Dans le dépôt GitHub : Settings > Pages > Source : « GitHub Actions », puis pousser sur
`main`.

## En local

    python3 -m http.server -d web 8000

## Fabriquer des sons : `extrait`

Outil en ligne de commande, indépendant de l'application : il télécharge l'audio et les
sous-titres d'une vidéo, puis découpe en mp3 chaque passage correspondant à une expression
régulière (casse et accents ignorés). Il faut Go, `yt-dlp` et `ffmpeg`.

    go run ./cmd/extrait URL                           # affiche le texte horodaté
    go run ./cmd/extrait -n URL "ne jurez pas"         # montre les passages sans découper
    go run ./cmd/extrait -o samples URL "ne jurez pas"
    go run ./cmd/extrait -o samples -nom jurez -t 12.5-15 URL   # par horaires, sans sous-titres

La première commande télécharge l'audio et les sous-titres dans le cache utilisateur
(`~/.cache/boite-a-sons` sous Linux) ; les suivantes découpent à partir de ces fichiers.

Autres options : `-lang`, `-avant`, `-apres` (secondes ajoutées), `-yt-dlp`.

## Extraire depuis une page web : `serveur`

Page où l'on donne l'URL d'une vidéo (tout site géré par yt-dlp) et une expression régulière. Les mp3 sont
publiés dans `samples/`, avec `boite-a-sons.zip` refait à chaque ajout. L'application lit la
liste dans `samples/index.json`. « +1 s avant » et « +1 s après » refont un son sous le même
nom, avec une seconde de plus à chaque appui. Si rien
ne correspond, la page propose de chercher le passage dans le texte. `-origines` fixe les sites autorisés à lire les sons.

    go build -o . ./cmd/extrait ./cmd/serveur
    ./serveur -extrait ./extrait -samples samples -yt-dlp yt-dlp

Il écoute sur `localhost:8765` et n'a pas d'authentification : à garder sur un réseau privé,
derrière un proxy HTTPS (l'application, servie en HTTPS, ne peut pas lire une adresse HTTP).
