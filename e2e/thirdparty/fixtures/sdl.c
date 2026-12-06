#include <SDL2/SDL.h>
#include <stdbool.h>
#include <string.h>

int main(int argc, char **argv) {
    bool splash = argc > 1 && strcmp(argv[1], "--splash") == 0;
    if (SDL_Init(SDL_INIT_VIDEO | SDL_INIT_TIMER) != 0) return 1;
    SDL_Window *window = SDL_CreateWindow("SDL2 input surface", 0, 0, 1024, 768, SDL_WINDOW_SHOWN);
    SDL_Renderer *renderer = SDL_CreateRenderer(window, -1, SDL_RENDERER_SOFTWARE);
    if (!window || !renderer) return 2;
    SDL_StartTextInput();
    int x = 80, y = 100, color = 70, count = 0;
    Uint32 delayed = 0, animation = 0;
    bool running = true, dirty = true, dragging = false;
    SDL_Event event;
    Uint32 launched = SDL_GetTicks();
    while (running) {
        if (SDL_WaitEventTimeout(&event, 16)) {
            switch (event.type) {
                case SDL_QUIT: running = false; break;
                case SDL_MOUSEBUTTONDOWN: dragging = true; color = (color + 40) % 220; dirty = true; break;
                case SDL_MOUSEBUTTONUP: dragging = false; break;
                case SDL_MOUSEMOTION: if (dragging) {x = event.motion.x; y = event.motion.y; dirty = true;} break;
                case SDL_MOUSEWHEEL: y += event.wheel.y * 25; dirty = true; break;
                case SDL_TEXTINPUT: count += (int)strlen(event.text.text); dirty = true; break;
                case SDL_KEYDOWN:
                    if (event.key.keysym.sym == SDLK_d) delayed = SDL_GetTicks() + 300;
                    else if (event.key.keysym.sym == SDLK_a) animation = SDL_GetTicks() + 350;
                    else if (event.key.keysym.sym == SDLK_n) SDL_CreateWindow("SDL2 second window", 180, 120, 400, 240, SDL_WINDOW_SHOWN);
                    else color = (color + 30) % 220;
                    dirty = true; break;
            }
        }
        Uint32 now = SDL_GetTicks();
        if (splash && now - launched > 1500) running = false;
        if (delayed && now >= delayed) {delayed = 0; color = 200; dirty = true;}
        if (animation) {x = 80 + (int)(now % 200); dirty = true; if (now >= animation) {animation = 0; x = 300;}}
        if (dirty) {
            SDL_SetRenderDrawColor(renderer, 25, 40, 60, 255); SDL_RenderClear(renderer);
            SDL_SetRenderDrawColor(renderer, (Uint8)color, 150, 200, 255);
            SDL_Rect box = {x, y, 120, 90}; SDL_RenderFillRect(renderer, &box);
            SDL_Rect typed = {20, 650, 10 + count * 8, 25}; SDL_RenderFillRect(renderer, &typed);
            SDL_RenderPresent(renderer); dirty = false;
        }
    }
    SDL_DestroyRenderer(renderer); SDL_DestroyWindow(window); SDL_Quit(); return 0;
}
