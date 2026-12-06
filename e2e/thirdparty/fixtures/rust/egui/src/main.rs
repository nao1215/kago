use eframe::egui::{self, pos2, vec2, Rect};
use egui_demo_lib::View;
#[derive(Default)]
struct Demo {
    gallery: egui_demo_lib::WidgetGallery,
    text: String,
    dialog: bool,
    animation: Option<std::time::Instant>,
    second: bool,
    splash: Option<std::time::Instant>,
}
impl eframe::App for Demo {
    fn update(&mut self, context: &eframe::egui::Context, _: &mut eframe::Frame) {
        if let Some(start) = self.splash {
            eframe::egui::CentralPanel::default().show(context, |ui| {
                ui.label("Starting egui demo");
            });
            if start.elapsed() >= std::time::Duration::from_millis(1500) {
                context.send_viewport_cmd(eframe::egui::ViewportCommand::Close);
            }
            context.request_repaint_after(std::time::Duration::from_millis(50));
            return;
        }
        egui::SidePanel::right("gallery")
            .exact_width(320.0)
            .resizable(false)
            .show(context, |ui| {
                self.gallery.ui(ui);
            });
        egui::CentralPanel::default().show(context, |ui| {
            let input = ui.put(
                Rect::from_min_size(pos2(20.0, 45.0), vec2(650.0, 32.0)),
                egui::TextEdit::singleline(&mut self.text),
            );
            input.context_menu(|ui| {
                if ui.button("Copy").clicked() {
                    ui.ctx().copy_text(self.text.clone());
                    ui.close_menu();
                }
            });
            ui.scope_builder(
                egui::UiBuilder::new()
                    .max_rect(Rect::from_min_size(pos2(20.0, 110.0), vec2(650.0, 400.0))),
                |ui| {
                    egui::ScrollArea::vertical()
                        .max_height(400.0)
                        .show(ui, |ui| {
                            for i in 0..80 {
                                ui.label(format!("Line {i:02}"));
                            }
                        });
                },
            );
            ui.scope_builder(
                egui::UiBuilder::new()
                    .max_rect(Rect::from_min_size(pos2(20.0, 550.0), vec2(100.0, 32.0))),
                |ui| {
                    ui.menu_button("File", |ui| {
                        if ui.button("Close menu").clicked() {
                            ui.close_menu();
                        }
                    });
                },
            );
            if ui
                .put(
                    Rect::from_min_size(pos2(180.0, 550.0), vec2(120.0, 32.0)),
                    egui::Button::new("Dialog"),
                )
                .clicked()
            {
                self.dialog = true;
            }
            if ui
                .put(
                    Rect::from_min_size(pos2(340.0, 550.0), vec2(120.0, 32.0)),
                    egui::Button::new("Animate"),
                )
                .clicked()
            {
                self.animation = Some(std::time::Instant::now());
            }
            let progress = self
                .animation
                .map_or(0.0, |start| (start.elapsed().as_secs_f32() / 0.35).min(1.0));
            ui.put(
                Rect::from_min_size(pos2(20.0, 610.0), vec2(650.0, 30.0)),
                egui::ProgressBar::new(progress),
            );
            if progress > 0.0 && progress < 1.0 {
                context.request_repaint();
            }
        });
        if self.dialog {
            let modal = egui::Modal::new(egui::Id::new("dialog")).show(context, |ui| {
                ui.label("egui dialog");
                if ui.button("Close").clicked() {
                    self.dialog = false;
                }
            });
            if modal.should_close() {
                self.dialog = false;
            }
        }
        if context.input(|input| input.key_pressed(eframe::egui::Key::F9)) {
            self.second = true;
        }
        if self.second {
            context.show_viewport_immediate(
                eframe::egui::ViewportId::from_hash_of("secondary"),
                eframe::egui::ViewportBuilder::default()
                    .with_title("egui second window")
                    .with_inner_size([400.0, 240.0]),
                |context, _| {
                    eframe::egui::CentralPanel::default().show(context, |ui| {
                        ui.label("Independent native viewport");
                    });
                },
            );
        }
    }
}
fn main() -> eframe::Result {
    let options = eframe::NativeOptions {
        viewport: eframe::egui::ViewportBuilder::default().with_inner_size([1024.0, 768.0]),
        ..Default::default()
    };
    eframe::run_native(
        "egui demo",
        options,
        Box::new(|cc| {
            let mut fonts = eframe::egui::FontDefinitions::default();
            let bytes = std::fs::read("/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc")
                .expect("install fonts-noto-cjk");
            fonts.font_data.insert(
                "cjk".into(),
                eframe::egui::FontData::from_owned(bytes).into(),
            );
            for names in fonts.families.values_mut() {
                names.push("cjk".into());
            }
            cc.egui_ctx.set_visuals(egui::Visuals::light());
            cc.egui_ctx.set_fonts(fonts);
            cc.egui_ctx
                .style_mut(|style| style.visuals.text_cursor.blink = false);
            Ok(Box::new(Demo {
                splash: std::env::args()
                    .any(|arg| arg == "--splash")
                    .then(std::time::Instant::now),
                ..Default::default()
            }))
        }),
    )
}
