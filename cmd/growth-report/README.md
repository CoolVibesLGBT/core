# CoolVibes katılım ve Premium raporu

Çıktı, ekip içi kullanım için toplu JSON verisidir. Komut web tarafında bir rota açmaz. Kişi, profil, IP adresi, gönderi, müşteri ve fatura kimliği yazdırmaz. Çok küçük grupların sonuçlarını tek tek dışarıya aktarmayın. Anahtarları komut satırına, koda veya tarayıcıya koymayın.

## Katılım

Yetkiyi yalnızca gereken sütunlara okuma izni olan bir raporlama hesabıyla verin. Bağlantı dizesini çalıştırma ortamında `GROWTH_DATABASE_URL` olarak tanımlayın. Sorgu PostgreSQL'de salt okunur bir işlem içinde çalışır. Süre sınırı bir dakikadır.

```sh
go run ./cmd/growth-report
```

Rapor tamamlanmış UTC günlerini kapsar. Bugünü dışarıda bırakır. Yalnız CoolVibes kullanıcı rollerine sahip hesapları sayar. Botları, ayrılmış sistem adlarını, yönetim rollerini, silinen, yasaklı ve beklemedeki hesapları hariç tutar. Test hesaplarına sıradan kullanıcı rolü verildiyse sayılabilirler.

| Alan | Yorum |
|---|---|
| `registrations_30d` | Son 30 tam günde kaydolan ve halen kapsama giren hesaplar |
| `first_24h` | İlk 24 saati tamamlanmış 30 günlük kayıt grubunda, bu süre içinde herkese açık paylaşım veya yanıt oluşturan hesaplar |
| `public_contributors_7d` | Son yedi tam günde en az bir uygun katkı yapan farklı hesaplar |
| `replies_to_others_7d` | Başka bir üyenin uygun gönderisine yazılan yanıt sayısı. Aynı kişinin birden çok yanıtı olabilir. |
| `public_contribution_by_signup_day` | Kayıttan sonraki 1., 7. ve 30. UTC gününde katkı verenlerin sayısı ve yüzdesi |

Her gün için son 30 uygun kayıt günü ayrı değerlendirilir. Örneğin 23 Aralık kaydının D7 günü 30 Aralık'tır. 31 Aralık UTC başında ölçüme girer. Kişi o gün birden çok paylaşım yapsa da bir kez sayılır. Payda yoksa yüzde `null` olur. D7 ilk kez yedinci günde yazanları da kapsar. Yalnızca okuyup çıkan ziyaretçiler ölçülmez.

Hesap ve gönderi görünürlüğünün ikisi de herkese açık olmalıdır. Sorgu sohbetleri, konum bildirimlerini, mekân kartlarını, silinen ve yayımlanmayan gönderileri kapsamaz. Profil gizliliği veya içerik değişince geçmiş sayılar değişebilir. Bu nedenle rapor tarihini saklayın.

## Premium ödemeleri

Stripe'ta yalnız fatura okuma için sınırlandırılmış ayrı canlı anahtarı `STRIPE_REPORT_KEY` ile sağlayın. Mevcut planların `STRIPE_MONTHLY_PRICE_ID` ve `STRIPE_YEARLY_PRICE_ID` değerleri de gereklidir. Komut uygulamanın ödeme anahtarını kullanmaz ve ödeme başlatmaz.

```sh
go run ./cmd/growth-report -stripe
```

Son 30 tam UTC gününde **oluşturulmuş** ve sorgu anında ödenmiş faturalar incelenir. [Stripe fatura listesi](https://docs.stripe.com/api/invoices/list) sayfalar halinde okunur. [Fatura](https://docs.stripe.com/api/invoices/object) satırlarının tamamı bu iki fiyattan birine ait olmalı ve fatura tutarı ilişkilendirilmiş canlı Stripe ödemelerinin toplamıyla eşleşmelidir. Eksik, karma, elle ödenmiş görünen veya sıfır tutarlı faturalar, doğrulanmamış tahsilatlar ve eski fiyatlar dışarıda kalabilir. `excluded_invoices` tüm dışlanan faturaları kapsar. Okuma hatasında kısmi toplam yayımlanmaz.

`by_currency` her para birimi için ödenmiş fatura sayısı ve en küçük para birimindeki brüt tutarı verir. Bir müşteri birden fazla fatura ödeyebilir. İadeler, itirazlar, vergiler ve masraflar düşülmez. Net gelir, aylık tekrar eden gelir ve benzersiz müşteri sayısı için ayrıca mutabakat gerekir.

## Doğrulama

`TEST_DATABASE_URL` ile ayrı bir PostgreSQL test veritabanı kullanın. Test geçici tabloları işlem sonunda geri alır. Stripe yanıtları yerel örneklerdir.

```sh
go test -count=1 -v ./cmd/growth-report
```
