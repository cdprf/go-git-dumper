# Go Git Dumper

Go Git Dumper, yapılandırma hataları nedeniyle web sitelerinde açığa çıkmış olan Git depolarını çıkarmak için kullanılan popüler git-dumper aracının Go dilinde yazılmış bir uygulamasıdır. Bu araç, dizin listelemesi devre dışı bırakılmış olsa bile `.git` dizininden ve ilgili dosyalardan erişilebilir dosyaları indirerek eksiksiz bir Git deposunu yeniden oluşturmaya çalışır.

## Özellikler

- Web sitelerinden Git depolarını çıkarır
- Daha hızlı çekim için eşzamanlı indirmeleri destekler
- Hem dizin listelenen hem de listelenmeyen `.git` klasörlerini işler
- Dizin geçişi saldırılarını önlemek için güvenlik önlemleri uygular
- Uzaktan kod çalıştırma işlemlerini önlemek için Git yapılandırma dosyalarını temizler
- Vekil sunucuları destekler (SOCKS4, SOCKS5, HTTP)
- Özelleştirilebilir başlıklar, kullanıcı ajanları ve istek parametreleri
- URL listelerinden toplu işlem yapma
- ZIP arşivlerine çıktı sıkıştırma

## Kurulum

Önce Go'nun yüklü olduğundan emin olun (sürüm 1.19 veya sonrası). Ardından:

```bash
git clone https://github.com/kullaniciadin/gogitdumper.git
cd gogitdumper
go mod tidy
go build .
```

Veya doğrudan yükleyin:

```bash
go install github.com/kullaniciadin/gogitdumper@latest
```

## Kullanım

```bash
gogitdumper [SEÇENEKLER] --url HEDEF_URL [--output-dir ÇIKTI_DİZİNİ]
```

### Seçenekler

- `--url`: Git deposunu içeren hedef URL (zorunlu)
- `-l, --list`: İşlenecek URL'lerin bulunduğu dosya
- `-o, --output-dir`: Çıkarılan depo için çıktı dizini (varsayılan: URL'nin ana bilgisayar adı)
- `-j, --jobs`: Eşzamanlı istek sayısı (varsayılan: 20)
- `-r, --retry`: Vazgeçmeden önce deneme sayısı (varsayılan: 3)
- `-t, --timeout`: Vazgeçmeden önce maksimum süre saniye cinsinden (varsayılan: 3)
- `-u, --user-agent`: İstekler için kullanılacak User-Agent (varsayılan: Firefox benzeri UA)
- `-H, --header`: Ek HTTP başlıkları (birden çok kez kullanılabilir)
- `--proxy`: Belirtilen vekil sunucuyu kullan (socks5://, socks4://, http:// destekler)
- `--client-cert-p12`: PKCS#12 formatında istemci sertifikası
- `--client-cert-p12-password`: İstemci sertifikası için parola
- `--compress`: İndirmeden sonra çıktı dizinini ZIP arşivine sıkıştır
- `--delete-after-compress`: Sıkıştırmadan sonra çıktı dizinini sil (--compress gerektirir)
- `--force-download`: Zaten var olan dosyaları yeniden indirmeye zorla
- `--max-files`: Etki alanına göre maksimum dosya sayısı (varsayılan: 15000)
- `-v, --version`: Sürüm bilgisini yazdır

### Örnekler

```bash
# Temel kullanım
gogitdumper --url http://ornek.com/.git --output-dir ./cikarilan_depo

# Özel başlıklar ve kullanıcı ajanı ile
gogitdumper --url http://ornek.com/.git --header "Authorization=Bearer token" --user-agent "CustomBot/1.0"

# Vekil sunucu ile
gogitdumper --url http://ornek.com/.git --proxy socks5://127.0.0.1:1080

# İndirmeden sonra çıktıyı ZIP arşivine sıkıştır
gogitdumper --url http://ornek.com/.git --compress

# ZIP arşivine sıkıştır ve orijinal dizini sil
gogitdumper --url http://ornek.com/.git --compress --delete-after-compress

# Bir dosyadaki çoklu URL'leri işle
gogitdumper --list urls.txt --compress

# Eşzamanlılığı ve zaman aşımını artır
gogitdumper --url http://ornek.com/.git --jobs 50 --timeout 10 --retry 5
```

## Nasıl Çalışır

Araç birkaç aşamada çalışır:

1. **Tespit**: Bir Git deposunun varlığını onaylamak için `.git/HEAD` dosyasının varlığını kontrol eder
2. **Dizin Listeleme**: Dizin listeleme etkinse `.git` dizinini özyinelemeli olarak indirmeye çalışır
3. **Dosya Keşfi**: Dizin listeleme devre dışıysa, Git nesnelerini ve referanslarını bulmak için çeşitli teknikler kullanır
4. **Nesne Kurtarma**: Referansları analiz ederek Git nesnelerini (commit'ler, ağaçlar, blob'lar) indirir
5. **Çıkartma**: Git işlemleri kullanarak çalışma ağacını geri yükler

## Güvenlik Uyarısı

**Bu yazılımı kendi sorumluluğunuzda kullanın!**

İndirdiğiniz deponun bir saldırgan tarafından kontrol edilmesi durumunda makinenizde uzaktan kod çalıştırılmasına neden olabileceğini bilmeniz gerekir. Bu araç, kendi sistemlerinin güvenliğini değerlendirmek için güvenlik profesyonelleri ve araştırmacılar için tasarlanmıştır.

## Katkıda Bulunma

Katkılar memnuniyetle karşılanır! Lütfen bir Pull Request göndermekten çekinmeyin. Büyük değişiklikler için, önce neyi değiştirmek istediğinizi tartışmak üzere bir konu açın.

## Lisans

Bu proje MIT Lisansı altında lisanslanmıştır - detaylar için LICENSE dosyasına bakın.