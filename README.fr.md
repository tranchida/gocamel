<div align="center">

# GoCamel

**Framework d'Intégration d'Entreprise pour Go**

[![Release](https://img.shields.io/badge/version-v1.4.0-blue)](https://github.com/tranchida/gocamel/releases/tag/v1.4.0)
[![Go Version](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go)](https://golang.org/)
[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)

🌐 **Langue / Language**: [**🇺🇸 English**](./README.md) | 🇫🇷 Français

</div>

---

GoCamel est une bibliothèque d'intégration d'entreprise inspirée d'[Apache Camel](https://camel.apache.org/), écrite en
Go. Elle fournit un puissant DSL pour créer des routes d'intégration connectant différents systèmes et services.

## ✨ Fonctionnalités

- 🔀 **Architecture Route & Endpoint** - DSL fluide pour construire des flux
- 🧾 **DSL YAML** - Routes déclaratives en YAML (syntaxe du DSL YAML d'Apache Camel), module optionnel `dsl/yaml`
- 📬 **Gestion des Messages** - Corps et en-têtes avec accesseurs typés (`GetBodyAsString`, `GetHeaderAsInt`, etc.)
- 🔄 **Contexte Camel** - Gestion du cycle de vie des routes et composants
- 📦 **Registre & Beans** - Enregistrez et recherchez des processeurs et beans personnalisés par nom
- ⚙️ **Processeurs** - Implémentation de logique personnalisée via l'interface `Processor` et `ProcessRef`
- ⚖️ **Routes Transactionnelles** - Pattern Unit of Work pour un traitement fiable
- 🧩 **Enterprise Integration Patterns** - Split, Aggregate, Multicast, Choice, Filter, Recipient List, Routing Slip, Wire Tap,
  Stop, ToD, Loop, Saga (état persistant, timeout par étape, reprise après crash optionnelle), Transform, Enrich,
  PollEnrich, Validate, Message History
- 🚑 **Gestion des Erreurs** - `ErrorHandler` de route, Dead Letter Channel, Do-Try-Catch et gestionnaires `OnException`
  par type d'erreur (correspondance `errors.Is`/`errors.As`, redelivery avec backoff, `Handled`/`Continued`)
- 📝 **Simple Language & JSONPath** - Expressions dynamiques (`${body}`, `${header.name}`, `${jsonpath:$.path}`, fonctions)
- 🧭 **XPath 1.0 & XML Schema (XSD)** - Prédicats XPath sans dépendance pour Choice/Filter/Split/Validate (`${xpath:...}`) et validation XSD (`ValidateXSD`, composant `validator:`)
- 🔌 **Composants Multiples** - HTTP, File, FTP, SFTP, SMB, Mail, SQL, Telegram, OpenAI, Cron, Redis, NATS, Go Channel (chan), TCP/UDP (net), etc.
- 🛠️ **API REST de Management** - Monitoring et contrôle inspiré de JMX
- 🔒 **Utilitaires de Sécurité** - Protection contre les traversées de répertoire, prévention des injections SQL,
  assainissement des entrées

## 📦 Installation

La version **v1.4.0** ajoute le support de NATS JetStream (consommateurs Pull durables, acquittements automatiques/manuels, déduplication et DLQ), les placeholders, secrets, validation à blanc et export de graphe dans le DSL YAML, les intercepteurs globaux et événements de cycle de vie dans le cœur, et migre `components/smb` vers `cloudsoda/go-smb2`. Voir le [CHANGELOG](CHANGELOG.md) et les [notes de version v1.4.0](site/src/content/docs/fr/releases/v1.4.0.md). Les versions jusqu'à v0.16.0 restent disponibles sous l'ancien chemin `gitlab.com/tranchida/gocamel`.

Go **1.27.0 ou ultérieur** est requis pour le cœur, les composants et les exemples. Le workspace et `.go-version` utilisent Go 1.27.0 par défaut.

Le module core (moteur de routage, EIPs, Simple Language et tous les
composants sans dépendance externe : direct, seda, chan, timer, http, exec,
template, sql, sql-stored, net, mock, validator, ainsi que XPath et XSD) n'a **aucune dépendance externe à l'exécution** et se compile sans
CGO (les tests utilisent le driver pure-Go `modernc.org/sqlite`) :

```bash
go get github.com/tranchida/gocamel@v1.4.0
```

Les composants qui s'appuient sur des bibliothèques tierces vivent dans leurs
propres modules Go — vous ne récupérez que les dépendances de ce que vous
utilisez réellement :

```bash
go get github.com/tranchida/gocamel/components/kafka@v1.4.0     # segmentio/kafka-go
go get github.com/tranchida/gocamel/components/grpc@v1.4.0      # google.golang.org/grpc
go get github.com/tranchida/gocamel/components/redis@v1.4.0    # go-redis
go get github.com/tranchida/gocamel/components/nats@v1.4.0     # nats.go
go get github.com/tranchida/gocamel/components/mongodb@v1.4.0  # mongo-driver
go get github.com/tranchida/gocamel/components/mail@v1.4.0     # SMTP/IMAP/POP3
go get github.com/tranchida/gocamel/components/ftp@v1.4.0
go get github.com/tranchida/gocamel/components/sftp@v1.4.0
go get github.com/tranchida/gocamel/components/smb@v1.4.0
go get github.com/tranchida/gocamel/components/telegram@v1.4.0
go get github.com/tranchida/gocamel/components/webex@v1.4.0     # Cisco Webex (WebSocket Mercury + REST)
go get github.com/tranchida/gocamel/components/openai@v1.4.0
go get github.com/tranchida/gocamel/components/anthropic@v1.4.0
go get github.com/tranchida/gocamel/components/ollama@v1.4.0
go get github.com/tranchida/gocamel/components/jev@v1.4.0       # Jev (OpenRouter Decisions API)
go get github.com/tranchida/gocamel/components/cron@v1.4.0     # robfig/cron
go get github.com/tranchida/gocamel/components/file@v1.4.0     # watcher fsnotify
go get github.com/tranchida/gocamel/components/stomp@v1.4.0    # go-stomp (ActiveMQ/JMS)
go get github.com/tranchida/gocamel/dsl/yaml@v1.4.0          # DSL YAML des routes (go.yaml.in/yaml/v3)
go get github.com/tranchida/gocamel/observability/prometheus@v1.4.0
go get github.com/tranchida/gocamel/observability/otel@v1.4.0
```

```go
import (
	"github.com/tranchida/gocamel"
	"github.com/tranchida/gocamel/components/redis"
)

ctx := gocamel.NewCamelContext()
ctx.AddComponent("redis", redis.NewRedisComponent())
```

Les métriques et le tracing sont des intercepteurs de route fournis par les
modules d'observabilité :

```go
import (
	gocamelotel "github.com/tranchida/gocamel/observability/otel"
	gocamelprom "github.com/tranchida/gocamel/observability/prometheus"
)

ctx.CreateRouteBuilder().
	From("timer:tick?period=5000").
	Intercept(gocamelprom.Metrics()).
	Intercept(gocamelotel.Tracing()).
	...
```

## 🚀 Démarrage Rapide

```go
package main

import (
    "log"

    "github.com/tranchida/gocamel"
)

func main() {
    context := gocamel.NewCamelContext()

    // period et delay du timer sont des entiers en millisecondes (défaut 1000)
    route, err := context.CreateRouteBuilder().
        From("timer:tick?period=5000").
        SetBody("Hello World").
        LogSimple("${body}").
        To("direct:output").
        Build()
    if err != nil {
        log.Fatal(err)
    }

    context.AddRoute(route)
    context.Start()
    select {}
}
```

## 🧾 DSL YAML pour les routes

Les routes peuvent aussi être déclarées en YAML avec le module optionnel `dsl/yaml`,
dont la syntaxe s'inspire du DSL YAML d'Apache Camel. Chaque step YAML est traduit
vers le DSL fluide `RouteBuilder` : une route YAML se comporte exactement comme son
équivalent Go.

```yaml
# routes.yaml
- route:
    id: orders
    from:
      uri: direct:orders
      steps:
        - unmarshal:
            json: {}
        - choice:
            when:
              - simple: "${body['priority'] == 'high'}"
                steps:
                  - to: direct:express
            otherwise:
              steps:
                - log: "standard order ${body['id']}"
                - to: direct:standard
```

```go
import yamldsl "github.com/tranchida/gocamel/dsl/yaml"

ctx := gocamel.NewCamelContext()
ctx.AddComponent("direct", gocamel.NewDirectComponent())
if _, err := yamldsl.LoadRoutesFromFile(ctx, "routes.yaml"); err != nil {
	log.Fatal(err) // ex. yaml dsl: line 12, column 19: unknown step "tooo" ...
}
ctx.Start()
```

Les erreurs indiquent la ligne et la colonne YAML fautives (`*yamldsl.ParseError`),
et le chargement est atomique (tout ou rien). Utilisez `yamldsl.WithPropertyResolver`
et `yamldsl.WithSecretResolver` pour résoudre les placeholders `{{prop:...}}` et
`{{secret:...}}` sans exposer de secrets dans les logs, erreurs ou URIs, ainsi que
`yamldsl.ParseAndValidate` / `yamldsl.ParseGraph` pour la validation à sec et l'export
du graphe de routes (`RouteSpec.FlowGraph()`). Voir la
[page DSL YAML](site/src/content/docs/fr/yaml-dsl.md).

## 📝 Exemples Simple Language

```go
// Expressions dynamiques
builder.From("direct:start").
    SimpleSetBody("Bonjour ${body} à ${date:now}").
    SimpleSetHeader("X-Request-ID", "${uuid}").
    To("direct:output")

// Routage basé sur le contenu
builder.From("direct:start").
    Choice().
        When("${header.priority == 'high'}").
            To("direct:urgent").
        When("${body['count'] > 100}").
            To("direct:large-batch").
        Otherwise().
            To("direct:normal").
    EndChoice()
```

## 🔌 Composants Disponibles

| Composant      | Description                    |
|----------------|--------------------------------|
| **HTTP**       | Serveur et client HTTP         |
| **Net**        | Sockets TCP/UDP bruts          |
| **Kafka**      | Messagerie Apache Kafka        |
| **STOMP**      | Messagerie ActiveMQ/JMS via STOMP |
| **gRPC**       | Client et serveur gRPC         |
| **File**       | Opérations système de fichiers |
| **FTP/SFTP**   | Transfert via FTP/SSH          |
| **SMB**        | Partages Windows/Samba         |
| **Direct**     | Routage synchrone en mémoire   |
| **SEDA**       | File asynchrone en mémoire     |
| **NATS**       | Messagerie événementielle asynchrone (Core NATS `nats:` et JetStream `nats-js:` / `jetstream=true` avec Pull consumers durables, `PubAck`, déduplication `Nats-Msg-Id`, retries et DLQ) |
| **Redis**      | Commandes & Messagerie Pub/Sub |
| **Go Channel** | Intégration de canal Go natif  |
| **Timer/Cron** | Déclencheurs planifiés         |
| **Telegram**   | Intégration Bot                |
| **Webex**      | Intégration Bot Cisco Webex (WebSocket Mercury + REST) |
| **OpenAI**     | ChatGPT/GPT-4 & fournisseurs compatibles OpenAI (OpenRouter, Groq, ...) |
| **Anthropic**  | API Messages Claude (native)  |
| **Jev**        | Décisions typées (oui/non, choix, score) via OpenRouter |
| **Ollama**     | LLMs locaux et Ollama Cloud (chat/generate/embed, API native) |
| **Mail**       | Email SMTP/IMAP/POP3           |
| **SQL**        | Requêtes base de données       |
| **SQL-Stored** | Appels de procédures stockées (`[]StoredProcedureParam`, paramètres `IN`) |
| **MongoDB**    | Opérations CRUD MongoDB        |
| **Template**   | Templates Go natifs            |
| **Exec**       | Exécution commandes système    |
| **Mock**       | Endpoint de test qui enregistre les échanges, avec attentes et substitution d'endpoints via `Route.AdviceWith` |
| **Validator**  | Validation XML Schema (XSD) du corps ou d'un en-tête (`validator:schemas/order.xsd`) |

## 🧾 Data Formats

| Data Format | Description                                                       |
|-------------|-------------------------------------------------------------------|
| **JSON**    | Marshal/unmarshal JSON avec `MarshalJson()` / `UnmarshalJson()` ou `Marshal(NewJSONDataFormat(...))` |
| **XML**     | Marshal/unmarshal XML avec `MarshalXml()` / `UnmarshalXml()` ou `Marshal(NewXMLDataFormat(...))` |
| **CSV**     | Marshal/unmarshal CSV avec `MarshalCSV()` / `UnmarshalCSV()` ou `Marshal(NewCSVDataFormat(...))` |
| **RSS**     | Marshal/unmarshal XML RSS avec `Marshal(NewRSSDataFormat())` et `Unmarshal(NewRSSDataFormat())` |
| **ZIP**     | Marshal/unmarshal d'archives ZIP avec `MarshalZip()` / `UnmarshalZip()` — prend en charge les archives protégées par mot de passe (WinZip AES-256 en lecture/écriture, ZipCrypto legacy en lecture) |
| **Tar.gz**  | Marshal/unmarshal d'archives tar.gz avec `MarshalTarGz()` / `UnmarshalTarGz()` |

Le unmarshal ZIP et tar.gz est durci contre les zip bombs (limite de taille
par entrée, `ZipMaxEntrySize` / `TarGzMaxEntrySize`) et contre les chemins
traversants (zip-slip/tar-slip). Une archive à entrée unique produit le contenu
brut du fichier ; une archive multi-entrées produit une `map[string][]byte`.
Au marshal, un body `[]byte`/`string` devient une entrée unique (nommée d'après
le header `CamelFileName` le cas échéant), et une `map[string][]byte` ou des
`ZipFiles` / `TarGzFiles` deviennent plusieurs entrées.

## 🧭 XPath & XML Schema (XSD)

Le core embarque un moteur XPath 1.0 et un validateur XSD 1.0 écrits avec la seule bibliothèque standard (ni CGO, ni libxml2).

```go
ns := gocamel.XPathNamespace("o", "urn:orders")

builder.From("direct:orders").
    ValidateXSD("schemas/order.xsd").                    // ou To("validator:schemas/order.xsd")
    Filter(gocamel.XPath("/o:order[o:total > 0]", ns)).  // tout gocamel.Predicate
    Choice().
        WhenXPath("/o:order[@priority='high']", ns).To("direct:urgent").
        When("${xpath:count(//item) > 10}").To("direct:bulk").
        Otherwise().To("direct:standard").
    EndChoice().
    SplitXPath("/o:order/o:item", ns).                   // un fragment XML par item
        To("direct:item").
    End()
```

- **XPath** : tous les axes XPath 1.0 (sauf `namespace::`), prédicats, opérateurs et fonctions de base (plus `ends-with`, `upper-case`, `lower-case`) ; les variables `$nom` sont résolues sur les en-têtes puis les propriétés de l'échange ; type de résultat via `XPathResult(...)` ; `XPathHeader(nom)` évalue un en-tête. Bornes : `MaxXMLDepth`, `MaxXMLNodes`, `MaxXPathNodeVisits`.
- **XSD** : éléments, types complexes/simples, sequence/choice/all, groupes, extension/restriction, wildcards, groupes de substitution, nillable, fixed, tous les types prédéfinis et facettes, `xs:include`/`xs:import` locaux (confinés au répertoire du schéma, ou un `fs.FS` comme `embed.FS` via `LoadXSDSchemaFS`). Un échec renvoie `*XSDValidationError` (ligne, chemin, message par problème) qui correspond à `ErrSchemaValidation` et `ErrValidationFailed`. Non supportés : contraintes d'identité (`xs:key`/`xs:unique`/`xs:keyref`), `xs:redefine`, `xsi:type`.

## 🔒 Sécurité

GoCamel inclut des utilitaires de sécurité intégrés pour se protéger contre les vulnérabilités courantes :

### Fonctionnalités de Sécurité

- **Protection contre les Traversées de Répertoire** - Prévient les attaques de traversée de répertoire et zip/tar-slip (`ConfineFileName`, `ValidatePathInDir`, `ValidateRemotePath`, rejet des entrées d'archive commençant par `/` ou `\`)
- **Prévention des Injections SQL** - La requête est une configuration de confiance, jamais interpolée avec les données du message ; les valeurs dynamiques sont liées en paramètres positionnels. L'analyse lexicale multi-dialecte rejette les requêtes superposées tout en acceptant guillemets, backticks, dollar-quoting et commentaires
- **Assainissement des Entrées** - Supprime les octets nuls et caractères de contrôle des entrées utilisateur
- **Validation des Chemins** - Garantit que les chemins restent dans les répertoires autorisés, en résolvant les liens symboliques (`O_NOFOLLOW` / `EvalSymlinks`) pour qu'un lien placé dans le répertoire de base ne puisse pas s'en échapper
- **Aucune Réflexion d'Identifiants** - Le consommateur HTTP ne renvoie jamais les en-têtes de la requête entrante (`Cookie`, `Authorization`, ...) dans sa réponse
- **Isolation des Redirections et Identifiants** - `HTTPComponent` bloque les redirections HTTPS→HTTP et retire les en-têtes sensibles lors des redirections cross-origin par défaut (`SetCheckRedirect`) ; les composants IA refusent les redirections 3xx ; `RedactURI` unifie 18 clés sensibles dans les journaux et erreurs
- **Lectures de Corps Bornées** - Les corps HTTP, IA, d'archives, mail et fichiers sont limités en taille (`DefaultMaxBodySize`, 32 Mio par défaut) pour prévenir l'épuisement mémoire
- **Confinement des Panics** - Un processeur qui panique fait échouer son exchange, pas le processus entier
- **URI Dynamiques Échappées** - `ToD`, `PollEnrich`, `RecipientList`, `RoutingSlip` et `DynamicRouter` évaluent les templates avec un échappement par position (`InterpolateURI` / `EvaluateURI`), bloquant l'injection d'options d'endpoint et le SSRF d'autorité
- **Isolation des En-têtes** - Les en-têtes internes `Camel*` ne franchissent jamais les frontières HTTP, gRPC, Kafka ou STOMP, les en-têtes protocolaires STOMP réservés et octets `\x00` sont bloqués, les `Authorization`/`Cookie` d'un client ne sont pas relayés sans activation explicite, et `Set-Cookie` n'est pas renvoyé à l'appel HTTP suivant
- **Ressources Bornées** - Le cache partagé de producers (1000), `MemoryIdempotentRepository` (`100_000`), `MemoryClaimCheckRepository` (`10_000`), les connexions du consommateur TCP (`maxConnections=1024`), la traversée JSONPath et les branches parallèles Split/RecipientList/WireTap (`MaxConcurrency`, 10) sont bornés par défaut
- **Liste Blanche et Confinement Exec** - Un en-tête `CamelExecCommandExecutable` ne peut choisir que l'exécutable de l'URI ou l'un de ceux listés dans `allowedExecutables`, et `workingDir` / `outFile` sont confinés contre la traversée et les liens symboliques
- **API de Management Protégée** - Protection contre le DNS rebinding et le CSRF, jeton bearer optionnel (`SetAuthToken`)

### Utilitaires de Sécurité (`security.go`)

```go
// Valider un chemin de fichier
err := gocamel.ValidatePath("/data/file.txt")
if err != nil {
    // Le chemin contient des motifs de traversée ou des octets nuls
}

// S'assurer que le chemin est dans un répertoire spécifique
err = gocamel.ValidatePathInDir("/data/output.txt", "/data")

// Vérifier si le chemin est sûr
isSafe := gocamel.IsSafePath("/data/file.txt", false)

// Assainir une entrée utilisateur
sanitized := gocamel.SanitizeInput(userInput)
```

### Bonnes Pratiques

- Toujours valider les chemins de fichiers provenant des entrées utilisateur
- Utiliser `ValidatePathInDir()` lors de l'utilisation d'uploads ou d'opérations de fichiers
- Ne jamais exécuter des commandes externes non assainies
- Utiliser le binding de paramètres pour les requêtes SQL au lieu de la concaténation de strings
- Installer un middleware sur le consommateur HTTP (`SetMiddleware`) avant de l'exposer à un réseau non fiable — il est livré sans authentification

## ⚠️ Notes de Migration

Deux comportements par défaut ont changé, pour la sécurité et l'alignement sur
Apache Camel. Les deux sont désactivables si l'ancien comportement est requis.

**L'en-tête `CamelSqlQuery` ne remplace plus la requête configurée.**
Il remplaçait la requête SQL dans son intégralité : tout composant reportant
des métadonnées externes sur les en-têtes pouvait donc donner à un appelant le
contrôle total de la requête. Il est désormais ignoré sauf opt-in explicite :

```go
// Avant : l'en-tête remplaçait silencieusement la requête
builder.To("sql://appdb?query=SELECT+1")

// Après : opt-in explicite, et uniquement avec des en-têtes de confiance
builder.To("sql://appdb?allowHeaderOverride=true&query=SELECT+1")
```

**Le producteur HTTP considère un statut ≥ 300 comme une erreur**, comme
Apache Camel. L'erreur enveloppe `gocamel.ErrHTTPStatus` ; le corps et
`CamelHttpResponseCode` restent disponibles sur `Out` :

```go
// Rétablir le comportement permissif précédent
http := gocamel.NewHTTPComponent()
http.SetThrowExceptionOnFailure(false)
```

**MongoDB `update` refuse un filtre vide**, y compris une clé `"filter"`
absente et un document vide (`{}` / `bson.M{}`). Comme `remove`, cela
mettrait à jour tous les documents de la collection. L'opération est rejetée
sauf opt-in explicite :

```go
// Opt-in explicite pour autoriser la mise à jour de toute la collection
builder.To("mongodb://myconn?collection=items&operation=update&allowUpdateAll=true")
```

Deux autres changements ne nécessitent probablement aucune action : découper un
corps `[]byte` produit désormais une seule part au lieu d'un exchange par
octet, et le consommateur HTTP ne renvoie plus les en-têtes entrants inchangés
dans sa réponse.

**Changements de la version v1.2.0.** Les messages perdus ou altérés sans erreur échouent désormais ou arrivent intacts. Ces points peuvent demander une action :

- **Corps :** une map, un slice ou une struct envoyée à un composant fichier, messagerie, mail, gRPC, réseau ou IA est une erreur, au lieu d'être envoyée sous sa représentation Go. Sérialisez-la d'abord (`MarshalJson()`).
- **`kafka` :** le producteur attend tous les réplicas synchronisés (`acks=one` ou `acks=none` pour l'assouplir), et un consommateur a besoin de `groupId` ou de `partition`.
- **`file`, `ftp`, `sftp`, `smb` :** avec `recursive=true`, `CamelFileName` contient le chemin relatif (`sub/a.txt` ; `${file:onlyname}` donne le nom seul), et les options distantes `move`/`moveFailed` conservent le sous-répertoire. Une valeur inconnue de `fileExist` ou de `readLock` est une erreur.
- **Idempotent consumer :** un message sans clé échoue au lieu d'être écarté comme doublon.
- **JSON :** les entiers au-delà de 2^53 sont décodés en `json.Number` au lieu d'un `float64` arrondi.
- **`http` :** les valeurs d'un header de requête répété sont jointes par `, `, et le client par défaut utilise les variables d'environnement de proxy.

**Changements de la version v1.0.0.** Ces correctifs de sécurité, concurrence et sémantique introduisent des changements visibles ou incompatibles :

- **Paramètres `sql-stored` :** les corps `map[string]any` non ordonnés sont rejetés (passez une slice ordonnée `[]gocamel.StoredProcedureParam`), et les paramètres `ParamDirectionOut` / `ParamDirectionInOut` retournent une erreur au lieu d'être liés silencieusement en `IN`.
- **Options URI `sql` et `sql-stored` :** les options (`query`, `procedure`, `allowHeaderOverride`, etc.) sont lues uniquement depuis la query string de l'URI, en ignorant les variables d'environnement.
- **Effacement de `In.Body` sans résultat (`sql`, `mongodb`, `redis`) :** `sql` (`outputType=SelectOne` à 0 ligne), `mongodb` (`operation=findOne` sur `mongo.ErrNoDocuments`, avec `CamelMongoDbResultTotal=0`) et `redis` (`command=GET` sur `redis.Nil`) mettent `In.Body` et `Out.Body` à `nil` pour ne pas conserver la requête, le filtre ou la clé en aval.
- **TLS et statut du consommateur `grpc` :** `GRPCConsumer` impose TLS 1.2+ et rejette `insecure=false` sans `certFile` et `keyFile` ; il lit `exchange.GetResponse()`, exige `CamelGrpcStatusCode > 0` pour les erreurs et assainit les détails internes. `GRPCProducer` applique `timeout` et filtre les en-têtes `Camel*`.
- **Cycle de vie `direct` :** `DirectProducer.Send` exige que le `DirectConsumer` cible soit démarré (`Start()`).
- **Redirections et gzip `http` :** `NewHTTPComponent` bloque les redirections HTTPS→HTTP et retire les en-têtes d'authentification lors des redirections cross-origin par défaut (`SetCheckRedirect`) ; le producteur retire `Accept-Encoding` sortant afin que `http.Transport` gère gzip de façon transparente.
- **Extraction d'archives (`zip`, `tar.gz`) :** rejette les entrées commençant par `/` ou `\` au lieu de retirer les slashs initiaux ; impose le contrôle CRC ZipCrypto et la vérification MAC avant déchiffrement WinZip AES.
- **Encodage et confinement `template` :** un `encoding` non UTF-8 échoue immédiatement à la création de l'endpoint, et `CamelTemplatePath` est confiné au répertoire du template de l'endpoint.
- **Composants IA (`anthropic`, `openai`, `ollama`, `jev`) :** rejettent les corps `nil` et les `baseURL` sans hôte/opaques, refusent les redirections 3xx et bornent les réponses à 32 Mio. `anthropic` désactive le chargement automatique d'environnement du SDK (`WithoutEnvironmentDefaults()`), lit `ANTHROPIC_API_KEY` et valide `temperature` dans `[0, 1]` ; `openai` lit `OPENAI_API_KEY`.
- **Interrogation et lecture `mail` :** `DefaultPollDelay` passe de `60µs` à `60s`, `maxMessageSize` vaut 32 Mio par défaut si `<= 0`, IMAP utilise `BODY.PEEK[]` et `UIDExpunge`, et POP3 utilise `RetrRaw`/MIME avec limites `LIST` et `QUIT` après `DELE`.
- **Écriture dans un répertoire `file` :** `CamelFileName` est obligatoire lorsque l'URI du producteur désigne un répertoire.
- **Dépôts en mémoire :** `MemoryIdempotentRepository` (`100_000`) et `MemoryClaimCheckRepository` (`10_000`, clés UUID) sont bornés par défaut.
- **`cron` :** `trigger.repeatCount=0` retourne sans planifier ; `deleteJob=false` conserve l'entrée lors de `Stop()` ; les préfixes `TZ=`/`CRON_TZ=` sans espace sont rejetés.
- **Simple Language et JSONPath :** le parseur récursif supprime les comparaisons ambiguës chaîne/flottant `==`/`!=` et utilise `int64` pour `file:length` ; JSONPath applique des bornes de cycle, profondeur (`1000`), résultats (`100_000`) et visites (`1_000_000`).

**Correctifs de la revue de sécurité précédente (depuis la v0.14.0).** Ces changements peuvent
aussi affecter des routes existantes :

- `ToD` échappe les valeurs interpolées selon leur position (échappement de
  requête dans la query string ; `?` et `#` échappés dans le chemin). Un
  template qui comptait sur un en-tête pour injecter du texte de requête brut
  doit désormais construire l'URI entière dans un seul placeholder
  (`ToD("${header.uri}")`), inséré tel quel et qui doit être de confiance.
- Le consommateur HTTP ignore les en-têtes de requête `Camel*` et n'émet jamais
  d'en-têtes `Camel*` dans sa réponse ; le producteur ne les envoie jamais au
  service amont.
- Le producteur HTTP ne relaie plus les `Authorization` ou `Cookie` inchangés
  d'un client vers le service amont. Pour un proxy qui doit les relayer :
  `SetForwardInboundCredentials(true)`.
- Le producteur HTTP rejette les corps autres que `[]byte`, `string`,
  `io.Reader` et `nil` (ils étaient envoyés comme un corps vide). Les en-têtes
  de réponse répétés sont stockés en `[]string`.
- La fonction de template `json` produit désormais du vrai JSON pour toute
  valeur (une map s'affichait `map[k:v]`) et échappe `<`, `>` et `&`.
- Les consommateurs SEDA et chan traitent les exchanges sous leur propre
  contexte et terminent les exchanges en file lors du `Stop` (borné par
  `shutdownTimeout`, 30 s par défaut).
- Le cache partagé de producers contient au plus 1000 producers
  (`SetProducerCacheSize`), et le consommateur TCP au plus 1024 connexions
  (`maxConnections`).
- Un `ErrorHandler` qui renvoie `nil` rejoue l'étape en échec ; ces rejeux sont
  désormais bornés (`MaxErrorHandlerRetries`). `DeadLetterHandled(true)` fait
  considérer un exchange envoyé en dead letter comme traité.

## 📚 Documentation

- [**Site de Documentation en Ligne**](https://gocamel.tranchida.cloud/fr/)
- [Exemples](examples/)
- [Architecture](https://gocamel.tranchida.cloud/fr/architecture/)
- [Référence API](https://gocamel.tranchida.cloud/fr/reference/)

## 🤝 Contribution

Les contributions sont les bienvenues ! Voir les [GitHub Issues](https://github.com/tranchida/gocamel/issues).

## ✍️ Auteur

**Giampaolo Tranchida** - [giampaolo@tranchida.ch](mailto:giampaolo@tranchida.ch)

## 📄 Licence

Licence Apache Version 2.0 - voir le fichier [LICENSE](LICENSE) pour les détails.

---

<div align="center">
  <sub>Fait avec ❤️ par [Giampaolo Tranchida](mailto:giampaolo@tranchida.ch) et l'équipe GoCamel</sub>
</div>

## Garanties de routage et de livraison

Chaque étape reçoit la sortie de la précédente, y compris les en-têtes ; les en-têtes supprimés le restent. Utilisez `exchange.GetResponse()` pour lire le message final combiné. Les branches parallèles Split, Multicast et RecipientList terminent leurs propres callbacks ; leur agrégation suit l’ordre d’entrée et intercepte les panics.

`PollEnrich` reçoit un seul message sans vider ni arrêter sa file. Il prend en charge `seda`, `chan` et les endpoints personnalisés implémentant `PollingEndpoint` ; les autres endpoints renvoient une erreur. Kafka et STOMP réessaient les traitements en échec (backoff exponentiel, borné par `maxRedeliveries`) et Kafka réessaie les commits avant de lire un autre message ; un message envoyé dans un `DeadLetterChannel` est commité au lieu d'être redélivré. Après `maxRedeliveries` (10 par défaut), un message en échec permanent est journalisé puis commité ; utilisez un `DeadLetterChannel` pour le conserver.

Consultez les [concepts de routage](site/src/content/docs/fr/concepts.md), les [contrats des EIP](site/src/content/docs/fr/eip.md) et les [notes de cycle de vie des composants](site/src/content/docs/fr/components.md).
