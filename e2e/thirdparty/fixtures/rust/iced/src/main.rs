use iced::widget::{button, column, scrollable, slider, text, text_input};
use iced::{Element, Task, Theme};
#[derive(Default)]
struct Controls {
    text: String,
    value: f32,
    count: u32,
}
#[derive(Debug, Clone)]
enum Message {
    Edit(String),
    Slide(f32),
    Increment,
    Delayed,
    Complete,
}
fn update(state: &mut Controls, message: Message) -> Task<Message> {
    match message {
        Message::Edit(value) => state.text = value,
        Message::Slide(value) => state.value = value,
        Message::Increment | Message::Complete => state.count += 1,
        Message::Delayed => {
            return Task::perform(
                async {
                    std::thread::sleep(std::time::Duration::from_millis(300));
                },
                |_| Message::Complete,
            )
        }
    }
    Task::none()
}
fn view(state: &Controls) -> Element<'_, Message> {
    column![
        text_input("Type here", &state.text)
            .on_input(Message::Edit)
            .padding(12),
        button("Increment").on_press(Message::Increment),
        button("Delayed redraw").on_press(Message::Delayed),
        text(format!("Count: {}", state.count)),
        slider(0.0..=100.0, state.value, Message::Slide),
        scrollable(column((0..80).map(|i| text(format!("Line {i:02}")).into()))).height(420),
    ]
    .padding(20)
    .spacing(20)
    .into()
}
fn main() -> iced::Result {
    iced::application("iced controls", update, view)
        .font(
            std::fs::read("/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc")
                .expect("install fonts-noto-cjk"),
        )
        .theme(|_| Theme::Light)
        .window_size((1024.0, 768.0))
        .run()
}
