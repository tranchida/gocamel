+++
title = "Simple Language"
weight = 14
+++
## Vue d'Ensemble

Simple Language est un langage d'expressions dynamiques inspiré d'Apache Camel. Il permet d'insérer des
placeholders d'expressions dans des chaînes pour le routage dynamique, la transformation de messages et le
traitement conditionnel.

## Syntaxe

Les expressions sont encadrées par `${...}` :

```go
"Bonjour ${body}"                  // Corps du message
"Priorité: ${header.priority}"     // Valeur d'en-tête
"ID: ${exchangeProperty.id}"       // Propriété d'échange
```

## Variables Intégrées

| Variable                   | Description         | Exemple                             |
|----------------------------|---------------------|-------------------------------------|
| `${body}`                  | Corps du message    | `${body}`                           |
| `${header.name}`           | Valeur d'en-tête    | `${header.Content-Type}`            |
| `${exchangeProperty.name}` | Propriété d'échange | `${exchangeProperty.correlationId}` |

## Fonctions Intégrées

| Fonction                        | Description               | Exemple                           |
|---------------------------------|---------------------------|-----------------------------------|
| `${date:now:format}`            | Horodatage actuel         | `${date:now:2006-01-02}`          |
| `${date:command+offset:format}` | Date avec arithmétique    | `${date:now+24h:2006-01-02}`      |
| `${date:header.name:format}`    | Date depuis un header     | `${date:header.birthDate:2006}`   |
| `${date:property.name:format}`  | Date depuis une propriété | `${date:property.expiry:RFC3339}` |
| `${date:file:format}`           | Date de modif. du fichier | `${date:file:2006-01-02}`         |
| `${random(max)}`                | Nombre aléatoire          | `${random(100)}`                  |
| `${uuid}`                       | Génération UUID           | `${uuid}`                         |

Il n'existe pas de fonction `${env:...}`. Les composants résolvent les variables
d'environnement via `gocamel.GetConfigValue` (recherche par nom exact et préfixée
par le scheme) — voir [Configuration](../configuration/).

**Décalages Arithmétiques :**

- `s` : Secondes (ex : `+30s`)
- `m` : Minutes (ex : `-5m`)
- `h` : Heures (ex : `+12h`)
- `d` : Jours (ex : `-7d`)

## JSONPath Language

GoCamel inclut le support intégré des requêtes JSONPath pour naviguer et extraire des données depuis des payloads JSON, sans dépendance externe.

| Fonction | Description | Exemple |
|---|---|---|
| `${jsonpath:$.path}` | Requête sur le corps JSON | `${jsonpath:$.user.name}` |
| `${jsonpath:$.store.book[0].title}` | Index de tableau | `${jsonpath:$.store.book[0].title}` |
| `${jsonpath:$.store.book[*].author}` | Wildcard de tableau | `${jsonpath:$.store.book[*].author}` |
| `${jsonpath:$..price}` | Recherche par descente récursive | `${jsonpath:$..price}` |
| `${jsonpath:header.name:$.path}` | Requête sur un en-tête JSON spécifique | `${jsonpath:header.Payload:$.id}` |

```go
builder.From("direct:orders").
    Choice().
        When("${jsonpath:$.order.total > 1000}").
            To("direct:high-value").
        Otherwise().
            To("direct:standard").
    EndChoice()
```

JSONPath prend en charge les sélecteurs entre crochets sensibles aux guillemets, les tranches négatives et la descente récursive `$..[...]` / `$..*`, tout en protégeant contre les cycles et dénis de service combinatoires (profondeur max `1000`, résultats max `100_000`, visites de nœuds max `1_000_000`).

## XPath Language

`${xpath:...}` évalue une expression XPath 1.0 sur le corps XML (moteur sans dépendance, voir [EIP](../eip/#xpath-et-xml-schema)).
Une expression non quotée se termine au premier espace hors crochets et parenthèses : une comparaison peut donc la suivre
dans le même `${...}` ; quotez l'expression (`'...'` ou `"..."`) pour y utiliser des espaces.

| Fonction | Description | Exemple |
|---|---|---|
| `${xpath:/chemin}` | Requête sur le corps XML | `${xpath:/order/customer}` |
| `${xpath:'expr avec espaces'}` | Expression quotée | `${xpath:'count(//item[@qty > 1])'}` |
| `${xpath:header.nom:/chemin}` | Requête sur le XML d'un en-tête | `${xpath:header.Payload:/order/@id}` |

```go
builder.From("direct:orders").
    Choice().
        When("${xpath:/order/total > 1000}").
            To("direct:high-value").
        Otherwise().
            To("direct:standard").
    EndChoice()
```

Un node-set renvoie la valeur textuelle de son nœud (un nœud), un `[]string` (plusieurs) ou `nil` (aucun) ; les
nombres sont des `float64`. Les variables (`$nom`) sont résolues sur les en-têtes puis les propriétés de l'échange.
Utilisez `gocamel.XPath(...)` avec `XPathNamespace(prefixe, uri)` pour les documents avec namespaces.

---

## File Language

File Language est une extension de Simple Language dédiée aux opérations liées aux fichiers. Elle fournit des fonctions
pour extraire des parties du nom de fichier, du chemin, de la taille, etc.

| Fonction                 | Description                                                  | Exemple                               |
|--------------------------|--------------------------------------------------------------|---------------------------------------|
| `${file:name}`           | Le nom du fichier (incluant le chemin)                       | `data/reports/monthly.json`           |
| `${file:name.noext}`     | Le nom du fichier mais sans l'extension                      | `data/reports/monthly`                |
| `${file:name.ext}`       | L'extension du fichier                                       | `json`                                |
| `${file:ext}`            | Alias pour `${file:name.ext}`                                | `json`                                |
| `${file:onlyname}`       | Le nom du fichier (sans le chemin)                           | `monthly.json`                        |
| `${file:onlyname.noext}` | Le nom du fichier (sans le chemin) et sans l'extension       | `monthly`                             |
| `${file:path}`           | Le chemin complet du fichier                                 | `/abs/path/data/reports/monthly.json` |
| `${file:size}`           | La longueur (taille) du fichier                              | `1234`                                |
| `${file:modified}`       | La date de dernière modification du fichier (format RFC3339) | `2023-05-10T10:00:00Z`               |

## Opérateurs de Comparaison

| Opérateur | Description         | Exemple                  |
|-----------|---------------------|--------------------------|
| `==`      | Égal                | `${body} == 'active'`    |
| `!=`      | Différent           | `${body} != 'inactive'`  |
| `>`       | Supérieur à         | `${header.count} > 10`   |
| `>=`      | Supérieur ou égal   | `${header.count} >= 10`  |
| `<`       | Inférieur à         | `${header.count} < 100`  |
| `<=`      | Inférieur ou égal   | `${header.count} <= 100` |
| `&&`, `and` | ET logique        | `a > 5 && b == 'x'`      |
| `||`, `or`  | OU logique        | `a > 5 || b == 'y'`      |
| `!`, `not`  | NON logique       | `${!header.disabled}`    |

Dans les prédicats (Filter, `When` de Choice, Validate), les opérateurs peuvent être placés dans un placeholder
(`${header.count > 10}`) ou, comme dans Apache Camel, entre les placeholders (`${header.count} > 10`,
`${header.a} == ${header.b}`, `not ${header.a}`, `${header.a} and ${header.b}`). Les deux formes comparent des valeurs typées. Un placeholder dans un littéral entre
guillemets (`${header.a} == '${header.b}'`) est rejeté à la construction de la route : comparez directement les
placeholders.

Simple Language utilise un analyseur récursif descendant avec un scanner `${...}` sensible aux guillemets. Les comparaisons appliquent une sémantique numérique/typée exacte (sans conversion flottante implicite sur `==`/`!=` entre chaînes et nombres), et `file:size` / `file:length` conservent la précision `int64`.

Une valeur `[]byte` est affichée et comparée comme du texte, et un nombre issu de JSON sans notation scientifique : `12345678` et non `1.2345678e+07`. Les entiers JSON au-delà de 2^53 sont décodés en `json.Number`, afin que les identifiants longs gardent leur valeur exacte.

## Navigation Null-safe

```go
${body?.field?.subfield}       // Accès sécurisé
```

## Notation par Crochets

```go
${body['key']}                 // Accès Map
${body[0]}                     // Index de tableau
${body['user']['name']}        // Accès imbriqué
```

## Exemples d'Utilisation

### Dans Choice EIP

```go
builder.From("direct:input").
    Choice().
        When("${header.priority} == 'high'").
            To("direct:urgent").
        When("${header.count} > 100").
            To("direct:large-batch").
        Otherwise().
            To("direct:normal").
    EndChoice()
```

### Dans Headers et Body

```go
builder.From("direct:start").
    SimpleSetHeader("X-Request-ID", "${uuid}").
    SimpleSetBody("Traité à ${date:now} pour l'utilisateur ${header.username}").
    To("direct:output")
```

### Dans Logging

```go
builder.From("direct:start").
    LogSimple("Traitement commande ${header.orderId} avec valeur ${body?.total}")
```

### Dans ToD (URI Dynamique)

```go
builder.From("direct:start").
    SetHeader("filename", "report.txt").
    ToD("file://output/${header.filename}")
```

## Expressions Complexes

### Chaîne Null-safe

```go
"Nom utilisateur: ${body?.user?.profile?.name}"
```

### Conditions Combinées

```go
builder.From("direct:start").
    Choice().
        When("${header.type} == 'A' && ${body.status} == 'active'").
            To("direct:processA").
        When("${header.priority} > 5 || ${random(10)} > 7").
            To("direct:random-priority").
    EndChoice()
```

## Formatage des Dates

```go
${date:now:yyyy-MM-dd HH:mm:ss}
${date:now:ISO8601}
```

## Référence Complète

### Fonctions de Chaîne

Chaînables sur toute expression (`${body.trim().uppercase()}`) ; les fonctions d'indexation et de remplissage (`substring`, `capitalize`, `padstart`, `padend`) opèrent en runes UTF-8 :

```go
${body.uppercase()}        // ou ${body.upper()}
${body.lowercase()}        // ou ${body.lower()}
${header.name.trim()}
${body.substring(0, 5)}
${body.size()}             // ou ${body.length()} : longueur en octets d'une chaîne, ou nombre d'éléments d'une slice, array ou map
```

### Fonctions Mathématiques

Opérations mathématiques via la fonction `math(...)`. Supporte les opérateurs de base (+, -, *, /, %) et les
parenthèses.

| Fonction                   | Description              | Exemple |
|----------------------------|--------------------------|---------|
| `${math(body * 2)}`        | Multiplie le corps par 2 | `20`    |
| `${math(header.val + 10)}` | Ajoute 10 au header      | `15`    |
| `${math((body + 2) * 3)}`  | Expression complexe      | `36`    |

### Fonctions Numériques

Utilitaires numériques pour les arrondis et transformations. Utilisables seuls ou dans `math()`.

| Fonction                                    | Description                       | Exemple                |
|---------------------------------------------|-----------------------------------|------------------------|
| `${round(val)}`                             | Arrondi à l'entier le plus proche | `${round(5.6)}` -> `6` |
| `${floor(val)}`                             | Arrondi vers le bas               | `${floor(5.6)}` -> `5` |
| `${ceil(val)}`                              | Arrondi vers le haut              | `${ceil(5.1)}` -> `6`  |
| `${abs(val)}`                               | Valeur absolue                    | `${abs(-10)}` -> `10`  |
| `${sqrt(val)}`                              | Racine carrée                     | `${sqrt(16)}` -> `4`   |
| `${sin(val)}`, `${cos(val)}`, `${tan(val)}` | Fonctions trigonométriques        | `${sin(0)}` -> `0`     |

---

## Fonctions Base64

Encodage et décodage de données en Base64.

| Fonction                  | Description                   | Exemple                        |
|---------------------------|-------------------------------|--------------------------------|
| `${base64:encode:target}` | Encode la cible en Base64     | `${base64:encode:body}`        |
| `${base64:decode:target}` | Décode la cible depuis Base64 | `${base64:decode:header.auth}` |

---

## Limite de Taille des Entrées

`gocamel.MaxSimpleInputBytes` est une variable de package (par défaut **1 MiB**) qui borne le coût des dizaines de
regex compilées que Simple Language utilise. Elle protège contre les dénis de service de type ReDoS via des
bodies ou headers contrôlés par un attaquant :

- `ParseSimpleTemplate` rejette les expressions plus grandes que la limite et retourne une erreur.
- `gocamel.Interpolate` retourne l'entrée inchangée si elle dépasse la limite, avec un log `WARN`.

Si vos routes interpolent légitimement de gros templates, augmentez la valeur explicitement au démarrage :

```go
import "github.com/tranchida/gocamel"

func init() {
    gocamel.MaxSimpleInputBytes = 8 << 20 // 8 MiB
}
```