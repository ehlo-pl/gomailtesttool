package wikicontent

import (
	"math/rand/v2"
	"os"
	"strings"
)

// sample is one built-in message used by BodySourceStatic. Subjects are kept
// ASCII because they are written into the header as is. Neither the subject nor
// the start of the body may give the message away as a test.
type sample struct {
	lang    string // BCP 47 tag for Content-Language
	subject string
	body    string
}

// samples are filler texts in several languages, then made-up business and
// personal mails. All names, companies and events are fictitious.
var samples = []sample{
	// Filler text.
	{"la", "Dolor sit amet", `Sed ut perspiciatis unde omnis iste natus error sit voluptatem accusantium
doloremque laudantium, totam rem aperiam, eaque ipsa quae ab illo inventore
veritatis et quasi architecto beatae vitae dicta sunt explicabo.

Lorem ipsum dolor sit amet, consectetur adipiscing elit. Sed do eiusmod tempor
incididunt ut labore et dolore magna aliqua.`},
	{"pl", "Za oknem", `Za oknem powoli zapada wieczór, a w całym mieście zapalają się kolejne światła.
Ktoś parzy herbatę, ktoś inny przegląda stare zdjęcia i uśmiecha się do siebie.

Zażółć gęślą jaźń — ten krótki ciąg słów sprawdza, czy wszystkie polskie znaki
dotarły bez uszczerbku.`},
	{"de", "Morgen in der Gasse", `Am frühen Morgen liegt der Nebel über den Wiesen, und die Straßen sind noch
völlig still. Ein Bäcker öffnet seine Tür, und der Duft von frischem Brot zieht
durch die Gasse.

Zwölf Boxkämpfer jagen Viktor quer über den großen Sylter Deich.`},
	{"fr", "Le matin sur les toits", `Le soleil se lève doucement sur les toits de la vieille ville. Une fenêtre
s'ouvre, une cafetière siffle et les premiers passants traversent la place.

Portez ce vieux whisky au juge blond qui fume.`},
	{"es", "La tarde en la plaza", `La tarde cae despacio sobre los campos y el aire huele a lluvia reciente. En la
plaza, los niños juegan mientras los mayores conversan sin ninguna prisa.

El veloz murciélago hindú comía feliz cardillo y kiwi.`},
	{"it", "Il mercato del mattino", `Al mattino il mercato si riempie di voci, colori e profumi. I banchi espongono
pomodori maturi, basilico fresco e pane appena sfornato.

Quel vituperabile xenofobo zelante assaggia il whisky ed esclama: alleluja!`},
	{"pt", "Tarde junto ao rio", `O vento sopra devagar junto ao rio enquanto os barcos regressam ao porto. Nas
esplanadas, as conversas prolongam-se até ao fim da tarde.

Um pequeno jabuti xereta viu dez cegonhas felizes.`},
	{"uk", "Ranok u misti", `Вранці місто прокидається повільно: відчиняються вікна, гудуть перші трамваї,
а з маленької кав'ярні на розі пахне свіжою випічкою.

Жебракують філософи при ґанку церкви в Гадячі, ще й шатро їхнє п'яне знаємо.`},
	{"el", "Proi sto limani", `Το πρωί η θάλασσα είναι ήρεμη και οι ψαρόβαρκες επιστρέφουν αργά στο λιμάνι.
Στην προκυμαία, ένας γέρος διαβάζει την εφημερίδα του δίπλα σε έναν καφέ.

Ξεσκεπάζω την ψυχοφθόρα βδελυγμία.`},
	{"ja", "Asa no machi", `朝の町はまだ静かで、小さな喫茶店からコーヒーの香りが漂ってきます。
川沿いの道では、犬を連れた人がゆっくりと歩いています。

いろはにほへと ちりぬるを わかよたれそ つねならむ。`},

	// Business mails.
	{"en", "Agenda for Thursday's planning meeting", `Hi all,

Here is the agenda for Thursday at 10:00:

1. Status of the warehouse system migration
2. Staffing for the first quarter
3. Open risks and owners

Please add any other topics by Wednesday noon.

Best regards,
Dana Whitfield
Project Lead`},
	{"en", "Quarterly report draft ready for review", `Hello Martin,

The draft of the quarterly report is ready. Revenue is slightly above plan, while
support costs grew more than we expected. I have marked the two sections where I
still need your numbers.

Could you send your comments by Friday?

Thanks,
Priya`},
	{"en", "Scheduled maintenance on Saturday night", `Dear colleagues,

The file servers will be unavailable on Saturday from 22:00 to 02:00 while we
replace storage hardware. Save your work and close any open documents before you
leave on Friday.

Kind regards,
IT Operations`},
	{"en", "Follow-up on our proposal", `Dear Ms. Okafor,

Thank you for your time on Tuesday. As discussed, we can deliver the first phase
within eight weeks of a signed order, and training for up to twenty users is
included.

I would be glad to answer any questions from your team.

Sincerely,
Tomas Berg
Northwind Logistics`},
	{"en", "New colleague starting next Monday", `Hi team,

Jordan Lee joins us on Monday as a systems analyst. Jordan will sit with the
integration group for the first two weeks. Please stop by to say hello, and
invite them to your regular meetings where it makes sense.

Cheers,
Helen`},

	// Personal mails.
	{"en", "Dinner on Saturday?", `Hey Sam,

Are you two free on Saturday evening? We are finally trying that mushroom risotto
recipe and there will be far too much of it. Come around seven, and bring nothing
but yourselves.

Love,
Alex`},
	{"en", "Photos from the mountains", `Hi Mum,

We got back last night, tired but happy. The weather held for three days out of
four, and the kids made it to the upper lake without a single complaint (almost).
I will sort the photos this week and send you the best ones.

Kisses,
Kasia`},
	{"en", "Happy birthday!", `Happy birthday, old friend!

I still remember the year you tried to bake your own cake and we ended up eating
toast with candles in it. I hope today is calmer and tastier.

Let's catch up properly soon.

Chris`},
	{"en", "Can you water my plants?", `Hi Robin,

I am away from the 3rd to the 10th. Could you water the plants twice while I am
gone? The key is with the neighbour in flat 4. The basil is the dramatic one, so
please start there.

Thank you so much!
Nina`},
	{"en", "That book you asked about", `Hello Marek,

I found the book you were asking about, the one with the lighthouse on the cover.
It was behind the sofa the whole time. I can drop it off on Sunday on my way to
the market, if you are home.

Take care,
Ola`},
}

// fillStatic is Fill for BodySourceStatic: a random built-in sample becomes the
// body, with the original body moved to the last line, and gives the subject
// when no subject was given. Headers mark the message as a test and name its
// language and encoding.
func fillStatic(msg Message, defaultSubject string) string {
	s := samples[rand.IntN(len(samples))]
	if *msg.Subject == defaultSubject {
		*msg.Subject = s.subject
	}
	*msg.Body = s.body + "\n\n" + *msg.Body
	if msg.Headers != nil {
		*msg.Headers = append(*msg.Headers,
			"X-Testing: true "+computerName(),
			"Content-Language: "+s.lang,
			"X-Content-Encoding: UTF-8",
		)
	}
	return s.subject
}

// computerName is %COMPUTERNAME% on Windows and the host name elsewhere.
func computerName() string {
	if name := strings.TrimSpace(os.Getenv("COMPUTERNAME")); name != "" {
		return name
	}
	if name, err := os.Hostname(); err == nil && name != "" {
		return name
	}
	return "unknown"
}

// XLanguageHeader renames Content-Language to X-Content-Language, for APIs that
// do not take that header as is: Microsoft Graph and EWS want custom headers to
// start with "X-", and JMAP forbids "Content-" headers on an Email object.
func XLanguageHeader(headers []string) []string {
	for i, h := range headers {
		if strings.HasPrefix(h, "Content-Language:") {
			headers[i] = "X-" + h
		}
	}
	return headers
}
