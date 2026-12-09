# Следующий TEST — согласованные изменения (план, не реализация)

Базовая версия 0.1.4 TEST. Зафиксировано 2026-12-09 по запросу владельца. Текущую версию не менять и новую сборку не запускать, пока владелец не закончит сбор журналов и не попросит внедрить изменения. Предполагаемая версия 0.1.5 TEST; номер согласовать с актуальным состоянием ветки. Сначала разобрать новые журналы Hikvision и Dahua; не считать прежние гипотезы доказанными.

## 1. Диагностическое исследование заголовков Hikvision

Отдельный явно включаемый режим «Исследование протокола» (по умолчанию выключен). При неизвестной границе IMKH/RTP сохранять до 64 КиБ реально прочитанных данных перед аномалией и до 64 КиБ после неё, абсолютное смещение в TCP-потоке, предыдущие/следующие подтверждённые границы пакетов, их длины, RTP sequence/timestamp/PT, причину обнаружения аномалии и результат resync. При EOF или Stop честно отмечать неполный образец; не читать блокирующе 64 КиБ вперёд ради диагностики и не вмешиваться в медиапарсер. Не сохранять авторизацию, HTTP-заголовки с секретами, cookie и пароли. Захваты могут содержать видео/аудио; явно предупреждать. Не включать их в публичный Git.

Использовать структурную сигнатуру аномалии, а не хеш всего видеопотока; ограничить число уникальных образцов, общий объём на сеанс и повторные записи между переподключениями. Конкретные лимиты определить при реализации и явно документировать. Сохранять метаданные повторов даже при исчерпании бюджета, без бесконечного роста. Действующие в 0.0.9+ opt-in диагностические образцы 4 КиБ и ограниченный resync не отменять неявно. Не менять правила распознавания неизвестных заголовков до анализа реальных образцов; тестировать склеенные/разделённые пакеты, ложные совпадения, EOF, Stop, дедупликацию. Вариант отдельного захвата без FFmpeg рассмотреть при необходимости отделить сетевую проблему от производительности декодера; пока это дополнительная идея, не обязательная самостоятельная утилита.

## 2. Компактный интерфейс

- Объединить адрес, логин, пароль, протокол, CPU/декодер/GPU, JPEG/FPS, логирование, подробные/сырые данные, режим исследования, папку логов и прочие служебные настройки в верхний раскрываемый блок «Подключение и настройки». Туда же перенести существующий подраздел FFmpeg (проверка, установка, обновление, откат, автоматическая проверка), сохранив собственное сворачивание. Диагностический Dahua-подраздел рассмотреть как часть настроек; рабочий таймлайн не прятать.
- При запуске/неуспешной авторизации блок открыт. После успешного подключения автоматически сворачивается целиком, включая поля адреса/логина/пароля. Возможность раскрыть вручную в подключённом состоянии; не сбрасывать её при обновлении статистики или переподключении отдельных камер. Пароль не сохранять.
- Видеостена должна находиться максимально высоко; постоянно доступны переключатели «Живое видео»/«Архив», выбор камер и обычное управление архивом. Показать краткий статус подключения в заголовке свёрнутого блока без секретов.
- Оставить штатную кнопку подключения/отключения внутри блока. В шапке добавить вторую кнопку «Отключиться» непосредственно слева от «Завершить программу», активную только при установленном подключении. Обе вызывают один существующий путь отключения (остановка потоков, отмена архивных запросов/звука, очистка состояния). После отключения немедленно раскрыть блок. Ошибки отключения не должны скрывать доступ к настройкам. Новая кнопка не завершает локальный EXE.
- Перепроверить небольшой экран, ширину шапки, управление Enter и статус занятости, успешную/отклонённую авторизацию, ручное раскрытие/сворачивание, отключение обеими кнопками, переподключение камеры и переход в архив. Не ломать периодическую авторскую надпись: сейчас authorNotice использует геометрию leaseStatus; при удалении/скрытии индикатора рассчитать область по новому правому блоку кнопок.

## 3. Локальный сеанс

Нормальная надпись «Локальный сеанс активен» лишняя: это статус владения вкладкой локального EXE, а не авторизации DVR. В текущем ui.html EventSource('/lease') получает connected/busy; lifecycle.go каждые 5 с отправляет SSE-комментарий heartbeat. onerror показывает предупреждение только если !quit && !leaseBusy, поэтому штатное завершение может оставить старую надпись. Убрать постоянный позитивный статус, сохранив сам механизм эксклюзивного управления вкладкой и предупреждения/блокировку UI при busy, потере связи. При штатном завершении явно очистить устаревшее состояние и показать завершение программы; при внезапном закрытии EXE сообщить о потере связи. Не утверждать, что lease активна по одному старому connected. Проверить завершение из UI и трея, остановку процесса, вторую вкладку и повторное подключение.

## 4. Иконка семейства Healthy

Концепция владельца: стилизованная «сигаретная пачка здорового человека», общая геометрия для линейки Healthy; цвет периметра у каждой программы свой. HealthyDVR — зелёный, HealthyBackup — синий, Inventory — коричневый (последние два пока лишь дизайн-ориентир, не изменять другие репозитории).

Текущий source/make_icon.py: логическая сетка 16x16, 3<=x<=12, 1<=y<=14; внешний фон прозрачный, внутренний RGB(32,38,46) #20262e, контур RGB(0,100,0) #006400, зелёная линия крышки и зелёная полоса y=10..12. Новые требования:
- Заполнить всю внешнюю квадратную площадь тем же непрозрачным серым #20262e, что и внутри пачки.
- Прямоугольник зелёного контура строго по центру горизонтально и вертикально, сохранить форму, пропорции, контур и линию крышки. Исходная сетка уже симметрична; проверить после генерации на всех разрешениях.
- Полосу имитации предупреждения о вреде курения сделать более светлой серой, примерно середина между текущим серым и белым (приблизительно RGB 144,147,150, #909396). Полоса только внутри зелёного контура, не перекрашивать сам периметр.
- Добавить ту же иконку справа от названия HealthyDVR, общей высотой двух строк — названия и подзаголовка «Многоканальный диагностический клиент». Без отдельного ряда и лишнего вертикального отступа.
- Обновить генератор и согласованно регенерировать ICO, icon_windows_amd64.syso, ресурс для браузерного заголовка (SVG/PNG или другой локальный встроенный ресурс) и при необходимости favicon. Проверить что иконки в Explorer/трее/интерфейсе совпадают, включая 16/32/48/64 пикселя. Не передавать EXE или бинарные ресурсы через Base64; при необходимости воспроизводимо генерировать ресурсы в CI перед Go build с проверкой PE. В этой задаче только план, без генерации и изменения бинарников.

## 5. Перед сборкой

Прочитать AGENTS.md, BUILD_AND_CI.md, DAHUA_PROTOCOL_RESEARCH.md. Сохранить SHA-256 checkout и уже внесённую миграцию Node 24 actions; проверить CI/артефакт. Обновить документацию после фактического внедрения. Ветка test; main и текущий 0.1.4 не изменять. Не помечать этот план выполненным до проверки. Предыдущие открытые задачи по производительности, GPU, архиву Dahua сохраняются отдельно.

## 6. 0.1.5 implementation status

Owner requested implementation after logs11. Settings collapsed on successful probe, top disconnect expands settings, brand icon immediately after title/subtitle, right-side actions on the same row. Normal lease label removed; red termination text replaces connection badge after confirmed quit. UI action journal logs/<YYYY-MM-DD>-ui/diagnostic.jsonl bounded 8 MiB/day, allowlisted typed values only. IMKH research: opt-in + logging, 8 distinct signatures per selected channel session (header + skip count + recovery flag), 64 KiB history and up to 64 KiB already consumed/buffered after, partial samples marked; research-NN.json not included in status. Does not read extra bytes to fill capture. Repeat counts at powers of two. Existing 4 KiB diagnostics retained. New icon generated during build using python make_icon.py, same 16x16 geometry, opaque #20262e exterior and #909396 warning stripe. Calendar fallback checks exact 285409284 against independent channel bitmap; unknown errors not treated as absence. Calendar loaded even when records fail. Live JPEG fps filter before scale. Hardware success, UI behavior and recorder behavior await owner verification. No GOP restart without network reconnect or native VOD in this version.

## 7. Follow-up after 0.1.5 — GPU fallback UI

Owner request (2026-12-09): when D3D11VA initialization or decoding fails and a live session falls back to CPU, the global decoder selector must visibly return to CPU and save that preference. Use explicit backend fallback state/event rather than guessing from FPS or a generic network error. Do not trigger a restart of working cameras just by changing the selector programmatically; existing successful GPU sessions may continue until manually restarted, while future starts use CPU. Log the fallback and retain the user's ability to deliberately retry D3D11VA. Verify simultaneous camera fallbacks and no repeated preference writes. Implement in the next build, not during the current overnight 0.1.5 Hikvision test.

## 8. 0.1.6 TEST

Explicit backend GPUFallback flag and UI handling added; saves CPU on first observed fallback per channel generation, does not restart healthy sessions. Expanded protocol research to inner packets and RTP sequence keyed by SSRC+PT. NVR diagnostics and experimental v2 login in docs/HIKVISION_NVR_RESEARCH.md. 5 FPS timestamp issue, Dahua GOP recovery and native VOD remain open. No claim of on-device verification.

## Contributor credits for future stable releases

Owner request: retain Valentin Kozin's original author and free-distribution notice in the periodic authorNotice (every 10 minutes for 15 seconds). When external contributions are accepted into a stable release, add a second line «При поддержке: ...» with the contributors' preferred public names/handles. Preserve original commit authorship and maintain CONTRIBUTORS.md with actual contributions. Do not list proposed/unmerged code as accepted contributions. Dimm is the first prospective contributor; confirm display name and accepted contribution before adding the in-app credit. Keep the notice overlay compact, without increasing the permanent header height; adapt to narrow windows and longer contributor lists. Apply when promoting the relevant changes to main, not as a standalone stable release now.

## 9. Native SDK integration 0.2.0 first stage

See docs/NATIVE_SDK_INTEGRATION.md. Integrated live native SDK transport, separate installer, dynamic native preview size, native archive index/clips/export, and Dimm credit. Main untouched. Remaining: continuous archive port, shared worker isolation across legacy/Dahua, multi-window walls with independent assignments/recovery, automatic codec research, RTSP and Dahua archive audio. Do not silently drop prior tasks.

0.2.0 stage-1 video wall implementation: up to eight browser popups, independent subsets of currently selected cameras, own fullscreen, live local polling (no duplicate connections), archive mirrors common timeline, recover selected window by close/recreate near main monitor (best effort). Native preview considers wall cell size. Multi-monitor real browser verification pending. Full independent source/session controllers are not implemented.
